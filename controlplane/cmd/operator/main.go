// Command operator runs the headscale multi-tenant control plane: a
// controller-runtime manager that reconciles cluster-scoped Tenant
// resources into per-tenant headscale instances.
//
// Configuration is by flags; values that differ per deployment default from
// environment variables set by the Deployment (POD_NAMESPACE). Logging uses
// controller-runtime's logr/zap integration, which is the convention for
// operators; the headscale core's zerolog is not used here.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/controller"
	"github.com/juanfont/headscale/controlplane/internal/ipam"
)

const (
	defaultLedgerName       = "tenant-address-ledger"
	leaderElectionID        = "controlplane.tenancy.know-me.tools"
	defaultMaxConcurrentRec = 2
	defaultAdminSecret      = "postgres-admin" //nolint:gosec // G101: a Secret name, not a credential.
)

type options struct {
	metricsAddr             string
	probeAddr               string
	leaderElect             bool
	namespace               string
	ledgerName              string
	maxConcurrentReconciles int
	postgresAdminSecret     string
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "operator:", err)
		os.Exit(1)
	}
}

func run() error {
	var opts options

	flag.StringVar(&opts.metricsAddr, "metrics-bind-address", ":8080", "Address the Prometheus metrics endpoint binds to; \"0\" disables it.")
	flag.StringVar(&opts.probeAddr, "health-probe-bind-address", ":8081", "Address the health and readiness probes bind to.")
	flag.BoolVar(&opts.leaderElect, "leader-elect", false, "Enable leader election so only one replica reconciles.")
	flag.StringVar(&opts.namespace, "namespace", os.Getenv("POD_NAMESPACE"),
		"Namespace holding the address ledger and leader-election lease (defaults to $POD_NAMESPACE).")
	flag.StringVar(&opts.ledgerName, "ledger-configmap", defaultLedgerName, "Name of the address ledger ConfigMap.")
	flag.IntVar(&opts.maxConcurrentReconciles, "max-concurrent-reconciles", defaultMaxConcurrentRec, "Parallel Tenant reconciles.")
	flag.StringVar(&opts.postgresAdminSecret, "postgres-admin-secret", defaultAdminSecret,
		"Secret holding the Postgres admin connection settings, as <name> (in --namespace) or <namespace>/<name>. "+
			"Keys: host, port, user, password, sslmode, dbname. Credentials are accepted only by this reference; "+
			"the shipped RBAC grants read access to Secrets in the operator namespace only.")

	zapOpts := zap.Options{}
	zapOpts.BindFlags(flag.CommandLine)
	flag.Parse()

	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&zapOpts)))

	if opts.namespace == "" {
		return errors.New("--namespace or $POD_NAMESPACE is required")
	}

	return start(opts)
}

func newScheme() (*runtime.Scheme, error) {
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		return nil, fmt.Errorf("register client-go types: %w", err)
	}

	if err := tenancyv1alpha1.AddToScheme(scheme); err != nil {
		return nil, fmt.Errorf("register tenancy types: %w", err)
	}

	return scheme, nil
}

func start(opts options) error {
	scheme, err := newScheme()
	if err != nil {
		return err
	}

	// Only objects the operator labels are cached; the reconciler reads
	// namespaces and NetworkPolicies it may not own through the API reader.
	managed := labels.SelectorFromSet(labels.Set{tenancyv1alpha1.LabelManagedBy: tenancyv1alpha1.ManagedByValue})

	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Scheme:                        scheme,
		Metrics:                       metricsserver.Options{BindAddress: opts.metricsAddr},
		HealthProbeBindAddress:        opts.probeAddr,
		LeaderElection:                opts.leaderElect,
		LeaderElectionID:              leaderElectionID,
		LeaderElectionNamespace:       opts.namespace,
		LeaderElectionReleaseOnCancel: true,
		Cache: cache.Options{
			ByObject: map[client.Object]cache.ByObject{
				&corev1.Namespace{}:           {Label: managed},
				&networkingv1.NetworkPolicy{}: {Label: managed},
			},
		},
	})
	if err != nil {
		return fmt.Errorf("create manager: %w", err)
	}

	allocator, err := ipam.NewAllocator(mgr.GetAPIReader(), mgr.GetClient(),
		types.NamespacedName{Namespace: opts.namespace, Name: opts.ledgerName})
	if err != nil {
		return fmt.Errorf("create address allocator: %w", err)
	}

	adminSecret, err := parseSecretRef(opts.postgresAdminSecret, opts.namespace)
	if err != nil {
		return err
	}

	reconciler := &controller.TenantReconciler{
		Client:                  mgr.GetClient(),
		APIReader:               mgr.GetAPIReader(),
		Allocator:               allocator,
		AdminSecret:             adminSecret,
		NewProvisioner:          controller.NewPostgresProvisioner,
		MaxConcurrentReconciles: opts.maxConcurrentReconciles,
	}
	if err := reconciler.SetupWithManager(mgr); err != nil {
		return fmt.Errorf("set up tenant controller: %w", err)
	}

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		return fmt.Errorf("add health check: %w", err)
	}

	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		return fmt.Errorf("add ready check: %w", err)
	}

	ctrl.Log.WithName("setup").Info("starting manager", "namespace", opts.namespace,
		"pool", allocator.Pool().Fingerprint(), "postgresAdminSecret", adminSecret.String())

	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		return fmt.Errorf("run manager: %w", err)
	}

	return nil
}

// parseSecretRef parses "<name>" or "<namespace>/<name>"; a bare name is
// resolved in defaultNamespace.
func parseSecretRef(ref, defaultNamespace string) (types.NamespacedName, error) {
	namespace, name, found := strings.Cut(ref, "/")
	if !found {
		namespace, name = defaultNamespace, ref
	}

	// The value is never echoed: if someone passed a connection string by
	// mistake, it would carry a password.
	for _, part := range []string{namespace, name} {
		if len(validation.IsDNS1123Subdomain(part)) > 0 {
			return types.NamespacedName{}, errors.New("--postgres-admin-secret must be <name> or <namespace>/<name> of a Secret")
		}
	}

	return types.NamespacedName{Namespace: namespace, Name: name}, nil
}
