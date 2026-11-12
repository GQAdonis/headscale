package controller

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/fakeheadscale"
	"github.com/juanfont/headscale/controlplane/internal/ipam"
	"github.com/juanfont/headscale/controlplane/internal/testenv"
)

// envLedgerKey is the ledger used by the envtest manager.
var envLedgerKey = types.NamespacedName{Namespace: "controlplane-system", Name: "tenant-address-ledger"}

// envProvisioner is the fake database provisioner of the envtest manager.
var envProvisioner = &fakeProvisioner{}

// envSuite is one envtest API server plus a running manager with the
// Tenant reconciler, shared by every envtest test in this package. It is
// started lazily so the fake-client tests run without envtest binaries.
type envSuite struct {
	env    *envtest.Environment
	client client.Client
	cancel context.CancelFunc
	done   chan error
	// fakes stand in for the tenant instances: a fake /api/v1 per tenant
	// namespace and a fake pods/exec. A fake kubelet makes Deployments
	// available with a Ready pod.
	fakes *instanceFakes
}

var (
	suiteOnce sync.Once
	suite     *envSuite
	errSuite  error
)

func TestMain(m *testing.M) {
	code := m.Run()

	if suite != nil {
		suite.cancel()

		if err := <-suite.done; err != nil {
			fmt.Fprintln(os.Stderr, "manager exited with error:", err)
		}

		if err := suite.env.Stop(); err != nil {
			fmt.Fprintln(os.Stderr, "stop envtest:", err)
		}

		suite.fakes.hs.Close()
	}

	stopSecuritySuite()

	os.Exit(code)
}

// requireEnvSuite returns the shared suite, skipping when envtest binaries
// are unavailable (see testenv.SkipIfUnavailable).
func requireEnvSuite(t *testing.T) *envSuite {
	t.Helper()
	testenv.SkipIfUnavailable(t)

	suiteOnce.Do(func() {
		suite, errSuite = startEnvSuite()
	})

	if errSuite != nil {
		t.Fatalf("start envtest suite: %v", errSuite)
	}

	return suite
}

func startEnvSuite() (*envSuite, error) {
	ctrl.SetLogger(zap.New(zap.UseDevMode(true), zap.WriteTo(os.Stderr)))

	env, err := testenv.New()
	if err != nil {
		return nil, err
	}

	cfg, err := env.Start()
	if err != nil {
		return nil, fmt.Errorf("start envtest: %w", err)
	}

	s, err := startManager(env, cfg)
	if err != nil {
		if stopErr := env.Stop(); stopErr != nil {
			fmt.Fprintln(os.Stderr, "stop envtest:", stopErr)
		}

		return nil, err
	}

	return s, nil
}

// startManager mirrors cmd/operator: same cache restrictions, an uncached
// API reader for the allocator and reconciler, concurrent reconciles.
func startManager(env *envtest.Environment, cfg *rest.Config) (*envSuite, error) {
	scheme, err := testenv.Scheme()
	if err != nil {
		return nil, err
	}

	direct, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		return nil, fmt.Errorf("create direct client: %w", err)
	}

	ctx, cancel := context.WithCancel(context.Background())

	if err := direct.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: envLedgerKey.Namespace}}); err != nil {
		cancel()

		return nil, fmt.Errorf("create operator namespace: %w", err)
	}

	// envtest has no Postgres: the database stage runs against the real
	// admin Secret read path and a fake provisioner. The provisioner itself
	// is covered by internal/pgprovision's integration tests.
	if err := direct.Create(ctx, adminSecretFixture()); err != nil {
		cancel()

		return nil, fmt.Errorf("create postgres admin secret: %w", err)
	}

	managed := labels.SelectorFromSet(labels.Set{tenancyv1alpha1.LabelManagedBy: tenancyv1alpha1.ManagedByValue})

	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme:                 scheme,
		Metrics:                metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: "0",
		Cache: cache.Options{
			ByObject: map[client.Object]cache.ByObject{
				&corev1.Namespace{}:           {Label: managed},
				&networkingv1.NetworkPolicy{}: {Label: managed},
				&appsv1.Deployment{}:          {Label: managed},
				&gatewayv1.HTTPRoute{}:        {Label: managed},
			},
		},
	})
	if err != nil {
		cancel()

		return nil, fmt.Errorf("create manager: %w", err)
	}

	alloc, err := ipam.NewAllocator(mgr.GetAPIReader(), mgr.GetClient(), envLedgerKey)
	if err != nil {
		cancel()

		return nil, fmt.Errorf("create allocator: %w", err)
	}

	r := &TenantReconciler{
		Client:                  mgr.GetClient(),
		APIReader:               mgr.GetAPIReader(),
		Allocator:               alloc,
		AdminSecret:             fakeAdminSecretKey,
		NewProvisioner:          envProvisioner.factory,
		MaxConcurrentReconciles: 4,
		// envtest installs the Gateway API CRDs (testenv.New).
		WatchRoutes: true,
	}

	hs := fakeheadscale.New()
	fakes := &instanceFakes{hs: hs, exec: &fakeExecutor{hs: hs}}
	fakes.wire(r)

	if err := r.SetupWithManager(mgr); err != nil {
		hs.Close()
		cancel()

		return nil, fmt.Errorf("set up reconciler: %w", err)
	}

	done := make(chan error, 1)

	go func() {
		done <- mgr.Start(ctx)
	}()

	go runFakeKubelet(ctx, direct)
	go runFakeGatewayController(ctx, direct)

	return &envSuite{env: env, client: direct, cancel: cancel, done: done, fakes: fakes}, nil
}
