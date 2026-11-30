package controller

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/fakeheadscale"
	"github.com/juanfont/headscale/controlplane/internal/ipam"
	"github.com/juanfont/headscale/controlplane/internal/testenv"
)

// Scenario DB-2 (D-02): the manager starts on an API server without the
// Gateway API CRDs, a Tenant is created, and the CRDs are installed
// afterwards.
//
//   - oracle: the route stage converges to RouteReady=True without a manager
//     restart;
//   - negative control: with re-discovery disabled by the test hook, the
//     stage stays RouteReady=False/GatewayAPIUnavailable.
//
// Each case gets its own API server, since installing the CRDs is the
// event under test.

// lateGatewayRecheck is the GatewayAPIUnavailable requeue in these tests.
const lateGatewayRecheck = 500 * time.Millisecond

// controlWindow is how long the negative control watches for convergence
// after the CRDs are installed: many recheck intervals.
const controlWindow = 10 * lateGatewayRecheck

func TestEnvGatewayAPIInstalledAfterStart(t *testing.T) {
	c, cfg := startLateGatewayManager(t, false)

	const name = "late-gw"

	createTenant(t, c, name)
	waitCondition(t, c, name, tenancyv1alpha1.ConditionRouteReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonGatewayAPIUnavailable)

	installGatewayAPI(t, cfg)

	tenant := waitReady(t, c, name)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionRouteReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
}

func TestEnvGatewayAPIInstalledAfterStart_RediscoveryDisabled(t *testing.T) {
	c, cfg := startLateGatewayManager(t, true)

	const name = "late-gw-off"

	createTenant(t, c, name)
	waitCondition(t, c, name, tenancyv1alpha1.ConditionRouteReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonGatewayAPIUnavailable)

	installGatewayAPI(t, cfg)

	require.Never(t, func() bool {
		tenant := &tenancyv1alpha1.Tenant{}
		if err := c.Get(context.Background(), types.NamespacedName{Name: name}, tenant); err != nil {
			return false
		}

		cond := meta.FindStatusCondition(tenant.Status.Conditions, tenancyv1alpha1.ConditionRouteReady)

		return cond == nil || cond.Reason != tenancyv1alpha1.ReasonGatewayAPIUnavailable
	}, controlWindow, envTick, "with re-discovery disabled RouteReady must stay GatewayAPIUnavailable")
}

// waitCondition waits for a Tenant condition with the given status and
// reason.
func waitCondition(t *testing.T, c client.Client, name, condType string, status metav1.ConditionStatus, reason string) {
	t.Helper()

	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		tenant := &tenancyv1alpha1.Tenant{}
		if !assert.NoError(ct, c.Get(context.Background(), types.NamespacedName{Name: name}, tenant)) {
			return
		}

		cond := meta.FindStatusCondition(tenant.Status.Conditions, condType)
		if assert.NotNil(ct, cond, "condition %s missing", condType) {
			assert.Equal(ct, status, cond.Status, cond.Message)
			assert.Equal(ct, reason, cond.Reason, cond.Message)
		}
	}, envTimeout, envTick)
}

// installGatewayAPI installs the standard-channel Gateway API CRDs into
// the running API server and waits until they are established.
func installGatewayAPI(t *testing.T, cfg *rest.Config) {
	t.Helper()

	dir, err := testenv.GatewayAPICRDDirectory(t.Context())
	require.NoError(t, err)

	_, err = envtest.InstallCRDs(cfg, envtest.CRDInstallOptions{Paths: []string{dir}, ErrorIfPathMissing: true})
	require.NoError(t, err, "install Gateway API CRDs")
}

// startLateGatewayManager starts an API server with only the tenancy CRDs
// and a manager configured like cmd/operator when the Gateway API is
// missing at start (WatchRoutes false, default label selector on the
// cache). Everything is stopped at the end of the test.
func startLateGatewayManager(t *testing.T, disableRediscovery bool) (client.Client, *rest.Config) {
	t.Helper()
	testenv.SkipIfUnavailable(t)

	env := &envtest.Environment{
		CRDDirectoryPaths:     []string{testenv.CRDDirectory()},
		ErrorIfCRDPathMissing: true,
	}

	cfg, err := env.Start()
	require.NoError(t, err, "start envtest")
	t.Cleanup(func() {
		if err := env.Stop(); err != nil {
			t.Logf("stop envtest: %v", err)
		}
	})

	scheme, err := testenv.Scheme()
	require.NoError(t, err)

	direct, err := client.New(cfg, client.Options{Scheme: scheme})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())

	require.NoError(t, direct.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: envLedgerKey.Namespace}}))
	require.NoError(t, direct.Create(ctx, adminSecretFixture()))

	managed := labels.SelectorFromSet(labels.Set{tenancyv1alpha1.LabelManagedBy: tenancyv1alpha1.ManagedByValue})

	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme:                 scheme,
		Metrics:                metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: "0",
		// Each test starts its own manager in this process; controller
		// names are otherwise process-wide unique.
		Controller: config.Controller{SkipNameValidation: ptr.To(true)},
		Cache: cache.Options{
			DefaultLabelSelector: managed,
			ByObject:             map[client.Object]cache.ByObject{&tenancyv1alpha1.Tenant{}: {Label: labels.Everything()}},
		},
		Client: client.Options{Cache: &client.CacheOptions{DisableFor: []client.Object{&corev1.Secret{}, &corev1.ConfigMap{}}}},
	})
	require.NoError(t, err, "create manager")

	alloc, err := ipam.NewAllocator(mgr.GetAPIReader(), mgr.GetClient(), envLedgerKey)
	require.NoError(t, err)

	r := &TenantReconciler{
		Client:                       mgr.GetClient(),
		APIReader:                    mgr.GetAPIReader(),
		Allocator:                    alloc,
		AdminSecret:                  fakeAdminSecretKey,
		NewProvisioner:               (&fakeProvisioner{}).factory,
		MaxConcurrentReconciles:      2,
		WatchRoutes:                  false,
		DisableGatewayAPIRediscovery: disableRediscovery,
		GatewayAPIRecheck:            lateGatewayRecheck,
	}

	hs := fakeheadscale.New()
	t.Cleanup(hs.Close)
	(&instanceFakes{hs: hs, exec: &fakeExecutor{hs: hs}}).wire(r)

	require.NoError(t, r.SetupWithManager(mgr))
	require.NotNil(t, r.routeWatch, "without WatchRoutes the HTTPRoute watch is deferred")

	done := make(chan error, 1)

	go func() { done <- mgr.Start(ctx) }()
	go runFakeKubelet(ctx, direct)
	go runFakeGatewayController(ctx, direct)

	t.Cleanup(func() {
		cancel()

		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Logf("manager exited: %v", err)
		}
	})

	return direct, cfg
}
