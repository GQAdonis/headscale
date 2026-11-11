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
	"regexp"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	"k8s.io/apimachinery/pkg/util/validation"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/controller"
	"github.com/juanfont/headscale/controlplane/internal/hsconfig"
	"github.com/juanfont/headscale/controlplane/internal/ipam"
	"github.com/juanfont/headscale/controlplane/internal/naming"
	"github.com/juanfont/headscale/controlplane/internal/podexec"
	"github.com/juanfont/headscale/controlplane/internal/workload"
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
	instance                instanceOptions
}

// instanceOptions are the tenant instance flags.
type instanceOptions struct {
	baseDomain           string
	image                string
	apiKeyExpiration     string
	preAuthKeyExpiration time.Duration
	logLevel             string
	storageSize          string
	storageClass         string

	gatewayNamespace            string
	gatewayPodSelector          string
	postgresNamespace           string
	postgresPodSelector         string
	dnsNamespace                string
	dnsPodSelector              string
	operatorPodSelector         string
	monitoringNamespaceSelector string

	derpHostname   string
	derpRegionID   int
	derpRegionCode string
	derpRegionName string
	derpSTUNPort   int
	derpPort       int
}

func bindInstanceFlags(fs *flag.FlagSet, o *instanceOptions) {
	fs.StringVar(&o.baseDomain, "base-domain", naming.BaseDomain,
		"Base domain: tenants are served at https://<tenant>.<base-domain> with MagicDNS <tenant>.ts.<base-domain>.")
	fs.StringVar(&o.image, "headscale-image", controller.DefaultHeadscaleImage,
		"headscale image for tenant instances; must be pinned by digest (…@sha256:…).")
	fs.StringVar(&o.apiKeyExpiration, "api-key-expiration", controller.DefaultAPIKeyExpiration,
		"Lifetime of minted admin API keys, in headscale's duration syntax (e.g. 90d, 720h).")
	fs.DurationVar(&o.preAuthKeyExpiration, "preauth-key-expiration", controller.DefaultPreAuthKeyExpiration,
		"Lifetime of the tenant's single-use pre-auth key.")
	fs.StringVar(&o.logLevel, "headscale-log-level", "info", "headscale log.level for tenant instances.")
	fs.StringVar(&o.storageSize, "headscale-storage-size", workload.DefaultStorageSize.String(),
		"Size of each tenant's PersistentVolumeClaim (holds the noise key).")
	fs.StringVar(&o.storageClass, "headscale-storage-class", "", "StorageClass of tenant PVCs; empty means the cluster default.")

	fs.StringVar(&o.gatewayNamespace, "gateway-namespace", "envoy-gateway-system",
		"Namespace of the Gateway data plane admitted to tenant instances on port 8080.")
	fs.StringVar(&o.gatewayPodSelector, "gateway-pod-selector", "",
		"Label selector (k=v,…) of Gateway data-plane pods; empty admits every pod in --gateway-namespace.")
	fs.StringVar(&o.postgresNamespace, "postgres-namespace", "controlplane-postgres",
		"Namespace of the tenant Postgres server tenant instances may reach on 5432.")
	fs.StringVar(&o.postgresPodSelector, "postgres-pod-selector", "app.kubernetes.io/name=postgres",
		"Label selector (k=v,…) of the Postgres pods; empty means every pod in --postgres-namespace.")
	fs.StringVar(&o.dnsNamespace, "dns-namespace", "kube-system", "Namespace of cluster DNS.")
	fs.StringVar(&o.dnsPodSelector, "dns-pod-selector", "k8s-app=kube-dns", "Label selector (k=v,…) of cluster DNS pods.")
	fs.StringVar(&o.operatorPodSelector, "operator-pod-selector", "app.kubernetes.io/name=controlplane-operator",
		"Label selector (k=v,…) of this operator's pods, admitted to tenant instances on port 8080.")
	fs.StringVar(&o.monitoringNamespaceSelector, "monitoring-namespace-selector", "tenancy.know-me.tools/metrics-scraper=true",
		"Label selector (k=v,…) of namespaces admitted to tenant metrics on port 9090; must not be empty.")

	fs.StringVar(&o.derpHostname, "derp-hostname", "", "Shared derper hostname; empty means derp.<base-domain>.")
	fs.IntVar(&o.derpRegionID, "derp-region-id", hsconfig.DefaultDERPRegionID, "Shared DERP region ID (900-999).")
	fs.StringVar(&o.derpRegionCode, "derp-region-code", hsconfig.DefaultDERPRegionCode, "Shared DERP region code.")
	fs.StringVar(&o.derpRegionName, "derp-region-name", hsconfig.DefaultDERPRegionName, "Shared DERP region name.")
	fs.IntVar(&o.derpSTUNPort, "derp-stun-port", 0, "Shared derper STUN port; 0 means 3478.")
	fs.IntVar(&o.derpPort, "derp-port", 0, "Shared derper HTTPS port; 0 means 443.")
}

// headscaleDuration is the syntax `headscale apikeys create --expiration`
// accepts (Prometheus model durations).
var headscaleDuration = regexp.MustCompile(`^([0-9]+(ms|s|m|h|d|w|y))+$`)

func selector(flagName, value string) (map[string]string, error) {
	set, err := labels.ConvertSelectorToLabelsMap(value)
	if err != nil {
		return nil, fmt.Errorf("--%s: %w", flagName, err)
	}

	return set, nil
}

// instanceConfig validates the instance flags.
func (o instanceOptions) instanceConfig(operatorNamespace string) (controller.InstanceConfig, error) {
	if err := naming.ValidateBaseDomain(o.baseDomain); err != nil {
		return controller.InstanceConfig{}, fmt.Errorf("--base-domain: %w", err)
	}

	if err := workload.ValidateImage(o.image); err != nil {
		return controller.InstanceConfig{}, fmt.Errorf("--headscale-image: %w", err)
	}

	if !headscaleDuration.MatchString(o.apiKeyExpiration) {
		return controller.InstanceConfig{}, fmt.Errorf("--api-key-expiration %q is not a duration like 90d", o.apiKeyExpiration)
	}

	if o.preAuthKeyExpiration <= 0 {
		return controller.InstanceConfig{}, errors.New("--preauth-key-expiration must be positive")
	}

	size, err := resource.ParseQuantity(o.storageSize)
	if err != nil {
		return controller.InstanceConfig{}, fmt.Errorf("--headscale-storage-size: %w", err)
	}

	network, err := o.networkConfig(operatorNamespace)
	if err != nil {
		return controller.InstanceConfig{}, err
	}

	derp := hsconfig.DERPRegion{
		RegionID:   o.derpRegionID,
		RegionCode: o.derpRegionCode,
		RegionName: o.derpRegionName,
		Hostname:   o.derpHostname,
		STUNPort:   o.derpSTUNPort,
		DERPPort:   o.derpPort,
	}
	if derp.Hostname == "" {
		derp.Hostname = hsconfig.DefaultDERPRegion(o.baseDomain).Hostname
	}

	if _, err := hsconfig.RenderDERPMap(derp); err != nil {
		return controller.InstanceConfig{}, fmt.Errorf("--derp-*: %w", err)
	}

	return controller.InstanceConfig{
		BaseDomain:           o.baseDomain,
		Image:                o.image,
		Network:              network,
		DERP:                 derp,
		LogLevel:             o.logLevel,
		StorageSize:          size,
		StorageClassName:     o.storageClass,
		APIKeyExpiration:     o.apiKeyExpiration,
		PreAuthKeyExpiration: o.preAuthKeyExpiration,
	}, nil
}

func (o instanceOptions) networkConfig(operatorNamespace string) (workload.NetworkConfig, error) {
	cfg := workload.DefaultNetworkConfig(operatorNamespace)

	var err error

	sel := []struct {
		flag  string
		value string
		into  *map[string]string
	}{
		{"gateway-pod-selector", o.gatewayPodSelector, &cfg.Gateway.PodLabels},
		{"postgres-pod-selector", o.postgresPodSelector, &cfg.Postgres.PodLabels},
		{"dns-pod-selector", o.dnsPodSelector, &cfg.DNS.PodLabels},
		{"operator-pod-selector", o.operatorPodSelector, &cfg.Operator.PodLabels},
		{"monitoring-namespace-selector", o.monitoringNamespaceSelector, &cfg.MonitoringNamespaceLabels},
	}
	for _, s := range sel {
		if *s.into, err = selector(s.flag, s.value); err != nil {
			return workload.NetworkConfig{}, err
		}
	}

	cfg.Gateway.Namespace = o.gatewayNamespace
	cfg.Postgres.Namespace = o.postgresNamespace
	cfg.DNS.Namespace = o.dnsNamespace

	if err := cfg.Validate(); err != nil {
		return workload.NetworkConfig{}, err
	}

	return cfg, nil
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
	bindInstanceFlags(flag.CommandLine, &opts.instance)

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

	// Validate instance flags before connecting to the cluster.
	instance, err := opts.instance.instanceConfig(opts.namespace)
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
				&appsv1.Deployment{}:          {Label: managed},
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

	executor, err := podexec.New(mgr.GetConfig())
	if err != nil {
		return fmt.Errorf("create pod executor: %w", err)
	}

	reconciler := &controller.TenantReconciler{
		Client:                  mgr.GetClient(),
		APIReader:               mgr.GetAPIReader(),
		Allocator:               allocator,
		AdminSecret:             adminSecret,
		NewProvisioner:          controller.NewPostgresProvisioner,
		MaxConcurrentReconciles: opts.maxConcurrentReconciles,
		Instance:                instance,
		Executor:                executor,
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
		"pool", allocator.Pool().Fingerprint(), "postgresAdminSecret", adminSecret.String(),
		"baseDomain", instance.BaseDomain, "headscaleImage", instance.Image)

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
