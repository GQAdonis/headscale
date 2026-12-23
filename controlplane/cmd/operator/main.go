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
	"context"
	"errors"
	"flag"
	"fmt"
	"math"
	"net"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/discovery"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/controller"
	"github.com/juanfont/headscale/controlplane/internal/hsconfig"
	"github.com/juanfont/headscale/controlplane/internal/ipam"
	"github.com/juanfont/headscale/controlplane/internal/naming"
	"github.com/juanfont/headscale/controlplane/internal/pgprovision"
	"github.com/juanfont/headscale/controlplane/internal/podexec"
	"github.com/juanfont/headscale/controlplane/internal/signin"
	"github.com/juanfont/headscale/controlplane/internal/verify"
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
	serviceAccount          string
	ledgerName              string
	maxConcurrentReconciles int
	postgresAdminSecret     string
	tenantDBConnectionLimit int
	instance                instanceOptions
	verify                  verifyOptions
	lifecycle               lifecycleOptions
}

// lifecycleOptions are the tenant lifecycle flags. Both take headscale's
// duration syntax, as --api-key-expiration does (so 7d and 168h are equal).
type lifecycleOptions struct {
	deletionGracePeriod string
	prefixQuarantine    string
}

// Lifecycle flag defaults (operator decisions 2026-11-14).
const (
	defaultDeletionGracePeriod = "168h"
	defaultPrefixQuarantine    = "720h"
)

func bindLifecycleFlags(fs *flag.FlagSet, o *lifecycleOptions) {
	fs.StringVar(&o.deletionGracePeriod, "deletion-grace-period", defaultDeletionGracePeriod,
		"How long a deleted Tenant is kept quiesced (instance scaled to zero, data kept) before its database, "+
			"namespace and address prefixes are purged, in headscale's duration syntax (e.g. 7d, 168h); must be greater than zero.")
	fs.StringVar(&o.prefixQuarantine, "prefix-quarantine", defaultPrefixQuarantine,
		"How long a purged tenant's address prefixes stay unavailable for reallocation, in headscale's duration syntax "+
			"(e.g. 30d, 720h); 0 makes them reusable at once.")
}

// config validates the lifecycle flags; every error names its flag.
func (o lifecycleOptions) config() (controller.LifecycleConfig, error) {
	grace, err := parseHeadscaleDuration(o.deletionGracePeriod)
	if err != nil {
		return controller.LifecycleConfig{}, fmt.Errorf("--deletion-grace-period: %w", err)
	}

	if grace <= 0 {
		return controller.LifecycleConfig{}, fmt.Errorf("--deletion-grace-period %q must be greater than zero", o.deletionGracePeriod)
	}

	quarantine, err := parseHeadscaleDuration(o.prefixQuarantine)
	if err != nil {
		return controller.LifecycleConfig{}, fmt.Errorf("--prefix-quarantine: %w", err)
	}

	if quarantine < 0 {
		return controller.LifecycleConfig{}, fmt.Errorf("--prefix-quarantine %q must not be negative", o.prefixQuarantine)
	}

	return controller.LifecycleConfig{DeletionGracePeriod: grace, PrefixQuarantine: quarantine}, nil
}

// verifyOptions configure the DERP client verification fan-out
// (shared-derp-verify-fanout task 5.1).
type verifyOptions struct {
	addr           string
	tenantTimeout  time.Duration
	deadline       time.Duration
	concurrency    int
	cacheTTL       time.Duration
	cacheSize      int
	globalInflight int
	perSourceRate  float64
	perSourceBurst int
}

// defaultVerifyAddr is the /verify listener. It is its own port, not the
// metrics or health server, so NetworkPolicy can admit only derper pods.
const defaultVerifyAddr = ":8081"

func bindVerifyFlags(fs *flag.FlagSet, o *verifyOptions) {
	fs.StringVar(&o.addr, "verify-addr", defaultVerifyAddr,
		"Address of the DERP client verification endpoint (POST /verify) the shared derper's -verify-client-url calls; \"0\" disables it.")
	fs.DurationVar(&o.tenantTimeout, "verify-tenant-timeout", verify.DefaultTenantTimeout,
		"Timeout of each tenant headscale /verify call.")
	fs.DurationVar(&o.deadline, "verify-deadline", verify.DefaultDeadline,
		"Overall deadline of one verification; must be at least --verify-tenant-timeout and below the derper's 5s timeout.")
	fs.IntVar(&o.concurrency, "verify-concurrency", verify.DefaultConcurrency,
		"Maximum concurrent tenant /verify calls per verification.")
	fs.DurationVar(&o.cacheTTL, "verify-cache-ttl", verify.DefaultCacheTTL,
		"How long an admit is cached per node key (denies are never cached); 0 disables the cache. "+
			"A node removed from its tenant may keep relay admission this long.")
	fs.IntVar(&o.cacheSize, "verify-cache-size", verify.DefaultCacheSize, "Maximum cached admits.")
	fs.IntVar(&o.globalInflight, "verify-global-inflight", verify.DefaultGlobalInflight,
		"Maximum verifications fanning out at once across all clients; beyond it requests are denied immediately (reason overloaded).")
	fs.Float64Var(&o.perSourceRate, "verify-per-source-rate", verify.DefaultPerSourceRate,
		"Verifications per second allowed per client address (the derper's Source); beyond it requests are denied (reason rate_limited).")
	fs.IntVar(&o.perSourceBurst, "verify-per-source-burst", verify.DefaultPerSourceBurst,
		"Burst of --verify-per-source-rate.")
}

// config validates the verify flags; enabled is false for --verify-addr=0.
func (o verifyOptions) config() (cfg verify.Config, enabled bool, err error) {
	if o.addr == "0" {
		return verify.Config{}, false, nil
	}

	cfg = verify.Config{
		TenantTimeout:  o.tenantTimeout,
		Deadline:       o.deadline,
		Concurrency:    o.concurrency,
		CacheTTL:       o.cacheTTL,
		CacheSize:      o.cacheSize,
		GlobalInflight: o.globalInflight,
		PerSourceRate:  o.perSourceRate,
		PerSourceBurst: o.perSourceBurst,
	}
	if err := cfg.Validate(); err != nil {
		return verify.Config{}, false, fmt.Errorf("--verify-*: %w", err)
	}

	return cfg, true, nil
}

// instanceOptions are the tenant instance flags.
type instanceOptions struct {
	baseDomain           string
	image                string
	allowedRepositories  string
	apiKeyExpiration     string
	preAuthKeyExpiration time.Duration
	defaultSignInIssuer  string
	logLevel             string
	storageSize          string
	storageClass         string

	gatewayNamespace            string
	gatewayPodSelector          string
	gatewayRef                  string
	gatewayListener             string
	gatewayControllerName       string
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
	fs.StringVar(&o.image, "headscale-image", "",
		"Required. headscale image for tenant instances, pinned by digest (<repo>[:tag]@sha256:<64 hex>). "+
			"There is no default: released images up to 0.29.x do not serve the HTTP /api/v1 this operator calls.")
	fs.StringVar(&o.allowedRepositories, "allowed-image-repositories", "",
		"Comma-separated image repositories (or prefixes ending in \"/\") a Tenant's spec.headscaleImage may come from. "+
			"Empty means the repository of --headscale-image (everything before \"@\", minus any :tag). "+
			"--headscale-image itself is always allowed.")
	fs.StringVar(&o.apiKeyExpiration, "api-key-expiration", controller.DefaultAPIKeyExpiration,
		"Lifetime of minted admin API keys, in headscale's duration syntax (e.g. 90d, 720h).")
	fs.DurationVar(&o.preAuthKeyExpiration, "preauth-key-expiration", controller.DefaultPreAuthKeyExpiration,
		"Lifetime of the tenant's single-use pre-auth key.")
	fs.StringVar(&o.defaultSignInIssuer, "default-sign-in-issuer", "",
		"OpenID Connect service (https address) of tenants whose spec.signIn names none; empty means each must name one.")
	fs.StringVar(&o.logLevel, "headscale-log-level", "info", "headscale log.level for tenant instances.")
	fs.StringVar(&o.storageSize, "headscale-storage-size", workload.DefaultStorageSize.String(),
		"Size of each tenant's PersistentVolumeClaim (holds the noise key).")
	fs.StringVar(&o.storageClass, "headscale-storage-class", "", "StorageClass of tenant PVCs; empty means the cluster default.")

	fs.StringVar(&o.gatewayNamespace, "gateway-namespace", workload.DefaultGatewayNamespace,
		"Namespace of the Gateway data-plane (Envoy proxy) pods admitted to tenant instances on port 8080. "+
			"Envoy Gateway runs them in its own namespace, whatever the Gateway's namespace.")
	fs.StringVar(&o.gatewayPodSelector, "gateway-pod-selector", defaultGatewayPodSelector,
		"Label selector (k=v,…) of the Gateway's Envoy proxy pods in --gateway-namespace; must not be empty.")
	fs.StringVar(&o.gatewayRef, "gateway", workload.DefaultGatewayNamespace+"/"+workload.DefaultGatewayName,
		"Shared Gateway (<namespace>/<name>) tenant HTTPRoutes attach to.")
	fs.StringVar(&o.gatewayListener, "gateway-listener", workload.DefaultGatewayListener,
		"Listener (sectionName) of --gateway serving *.<base-domain> over HTTPS.")
	fs.StringVar(&o.gatewayControllerName, "gateway-controller-name", controller.DefaultGatewayControllerName,
		"controllerName of the GatewayClass serving --gateway; only HTTPRoute status written by this controller counts as acceptance.")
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
	fs.IntVar(&o.derpSTUNPort, "derp-stun-port", hsconfig.DefaultDERPSTUNPort, "Shared derper STUN (UDP) port advertised in the DERP map.")
	fs.IntVar(&o.derpPort, "derp-port", hsconfig.DefaultDERPPort, "Shared derper HTTPS port advertised in the DERP map.")
}

// defaultGatewayPodSelector selects the Envoy proxy pods of the default
// Gateway envoy-gateway-system/tenants by the labels Envoy Gateway sets.
var defaultGatewayPodSelector = labels.SelectorFromSet(
	workload.GatewayProxyLabels(workload.DefaultGatewayNamespace, workload.DefaultGatewayName)).String()

// headscaleDuration is the syntax `headscale apikeys create --expiration`
// accepts (Prometheus model durations).
var headscaleDuration = regexp.MustCompile(`^([0-9]+(ms|s|m|h|d|w|y))+$`)

// headscaleDurationTerm is one <number><unit> term of a headscaleDuration.
var headscaleDurationTerm = regexp.MustCompile(`([0-9]+)(ms|s|m|h|d|w|y)`)

// validateAPIKeyExpiration requires a headscaleDuration greater than zero
// (final review W-04): every unit is positive, so the duration is positive
// exactly when some term's number is. "0d" or "0h0m" would mint keys that
// are expired on creation.
func validateAPIKeyExpiration(value string) error {
	if !headscaleDuration.MatchString(value) {
		return fmt.Errorf("--api-key-expiration %q is not a duration like 90d", value)
	}

	for _, term := range headscaleDurationTerm.FindAllStringSubmatch(value, -1) {
		n, err := strconv.ParseUint(term[1], 10, 64)
		if err != nil {
			return fmt.Errorf("--api-key-expiration %q: %w", value, err)
		}

		if n > 0 {
			return nil
		}
	}

	return fmt.Errorf("--api-key-expiration %q must be greater than zero", value)
}

// headscaleDurationUnits maps the units of headscaleDuration to their
// length; d, w and y are 24h, 7d and 365d, as in Prometheus model durations.
var headscaleDurationUnits = map[string]time.Duration{
	"ms": time.Millisecond,
	"s":  time.Second,
	"m":  time.Minute,
	"h":  time.Hour,
	"d":  24 * time.Hour,
	"w":  7 * 24 * time.Hour,
	"y":  365 * 24 * time.Hour,
}

// parseHeadscaleDuration parses a headscaleDuration with an optional
// leading minus sign; a bare "0" is zero, as in Prometheus model durations.
// The sign is accepted so that a negative value is refused by the caller's
// range check, with a message naming the flag, rather than as a syntax
// error.
func parseHeadscaleDuration(value string) (time.Duration, error) {
	body, negative := strings.CutPrefix(value, "-")
	if body == "0" {
		return 0, nil
	}

	if !headscaleDuration.MatchString(body) {
		return 0, fmt.Errorf("%q is not a duration like 7d or 168h", value)
	}

	var total time.Duration

	for _, term := range headscaleDurationTerm.FindAllStringSubmatch(body, -1) {
		n, err := strconv.ParseInt(term[1], 10, 64)
		if err != nil {
			return 0, fmt.Errorf("%q: %w", value, err)
		}

		unit := headscaleDurationUnits[term[2]]
		if n > (math.MaxInt64-int64(total))/int64(unit) {
			return 0, fmt.Errorf("%q is out of range", value)
		}

		total += time.Duration(n) * unit
	}

	if negative {
		total = -total
	}

	return total, nil
}

func selector(flagName, value string) (map[string]string, error) {
	set, err := labels.ConvertSelectorToLabelsMap(value)
	if err != nil {
		return nil, fmt.Errorf("--%s: %w", flagName, err)
	}

	return set, nil
}

// routeGateway validates --gateway, --gateway-listener and
// --gateway-controller-name.
func (o instanceOptions) routeGateway() (workload.GatewayRef, error) {
	namespace, name, found := strings.Cut(o.gatewayRef, "/")
	if !found {
		return workload.GatewayRef{}, fmt.Errorf("--gateway %q must be <namespace>/<name>", o.gatewayRef)
	}

	ref := workload.GatewayRef{Namespace: namespace, Name: name, Listener: o.gatewayListener}
	if err := ref.Validate(); err != nil {
		return workload.GatewayRef{}, fmt.Errorf("--gateway/--gateway-listener: %w", err)
	}

	// Gateway API GatewayController: <domain>/<path>. An empty value would
	// silently fall back to the default controller name.
	domain, path, found := strings.Cut(o.gatewayControllerName, "/")
	if !found || domain == "" || path == "" {
		return workload.GatewayRef{}, fmt.Errorf("--gateway-controller-name %q must be <domain>/<path>", o.gatewayControllerName)
	}

	return ref, nil
}

// instanceConfig validates the instance flags.
func (o instanceOptions) instanceConfig(operatorNamespace string) (controller.InstanceConfig, error) {
	if err := naming.ValidateBaseDomain(o.baseDomain); err != nil {
		return controller.InstanceConfig{}, fmt.Errorf("--base-domain: %w", err)
	}

	if o.image == "" {
		return controller.InstanceConfig{}, errors.New("--headscale-image is required (a digest-pinned headscale image built with the HTTP /api/v1)")
	}

	if err := workload.ValidateImage(o.image); err != nil {
		return controller.InstanceConfig{}, fmt.Errorf("--headscale-image: %w", err)
	}

	allowed, err := parseAllowedImageRepositories(o.allowedRepositories, o.image)
	if err != nil {
		return controller.InstanceConfig{}, err
	}

	if err := validateAPIKeyExpiration(o.apiKeyExpiration); err != nil {
		return controller.InstanceConfig{}, err
	}

	if o.preAuthKeyExpiration <= 0 {
		return controller.InstanceConfig{}, errors.New("--preauth-key-expiration must be positive")
	}

	if o.defaultSignInIssuer != "" {
		if err := signin.ValidateIssuer(o.defaultSignInIssuer); err != nil {
			return controller.InstanceConfig{}, fmt.Errorf("--default-sign-in-issuer: %w", err)
		}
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
		BaseDomain:               o.baseDomain,
		Image:                    o.image,
		AllowedImageRepositories: allowed,
		Network:                  network,
		DERP:                     derp,
		LogLevel:                 o.logLevel,
		StorageSize:              size,
		StorageClassName:         o.storageClass,
		APIKeyExpiration:         o.apiKeyExpiration,
		PreAuthKeyExpiration:     o.preAuthKeyExpiration,
		DefaultSignInIssuer:      o.defaultSignInIssuer,
	}, nil
}

// parseAllowedImageRepositories parses --allowed-image-repositories. An
// empty value means the repository of the default image (threat model
// L14); an explicit value must list only valid repositories or prefixes.
func parseAllowedImageRepositories(value, defaultImage string) ([]string, error) {
	if strings.TrimSpace(value) == "" {
		return []string{workload.ImageRepository(defaultImage)}, nil
	}

	parts := strings.Split(value, ",")
	allowed := make([]string, 0, len(parts))

	for _, part := range parts {
		prefix := strings.TrimSpace(part)
		if err := workload.ValidateRepositoryPrefix(prefix); err != nil {
			return nil, fmt.Errorf("--allowed-image-repositories: %w", err)
		}

		allowed = append(allowed, prefix)
	}

	return allowed, nil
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
	flag.StringVar(&opts.probeAddr, "health-probe-bind-address", ":8082", "Address the health and readiness probes bind to.")
	flag.BoolVar(&opts.leaderElect, "leader-elect", false, "Enable leader election so only one replica reconciles.")
	flag.StringVar(&opts.namespace, "namespace", os.Getenv("POD_NAMESPACE"),
		"Namespace holding the address ledger and leader-election lease (defaults to $POD_NAMESPACE).")
	flag.StringVar(&opts.serviceAccount, "service-account", controller.DefaultOperatorServiceAccount,
		"This operator's ServiceAccount (in --namespace), bound to ClusterRole controlplane-tenant-workload in every tenant namespace. "+
			"Admission policy controlplane-operator-rolebinding-scope pins it to controlplane-system/controlplane-operator; changing either needs a matching overlay.")
	flag.StringVar(&opts.ledgerName, "ledger-configmap", defaultLedgerName,
		"Name of the address ledger ConfigMap. The shipped Role grants get/update on tenant-address-ledger only.")
	flag.IntVar(&opts.maxConcurrentReconciles, "max-concurrent-reconciles", defaultMaxConcurrentRec, "Parallel Tenant reconciles.")
	flag.StringVar(&opts.postgresAdminSecret, "postgres-admin-secret", defaultAdminSecret,
		"Secret holding the Postgres admin connection settings, as <name> (in --namespace) or <namespace>/<name>. "+
			"Keys: host, port, user, password, sslmode, dbname. Credentials are accepted only by this reference; "+
			"the shipped RBAC grants read access to Secret postgres-admin in the operator namespace only.")
	flag.IntVar(&opts.tenantDBConnectionLimit, "tenant-db-connection-limit", pgprovision.DefaultConnectionLimit,
		"CONNECTION LIMIT of each tenant Postgres role (at least 2); tenant headscale pools are rendered one below it. "+
			"New tenant roles are refused while (tenant roles + 1) x this limit exceeds max_connections - superuser_reserved_connections - 5.")
	bindInstanceFlags(flag.CommandLine, &opts.instance)
	bindVerifyFlags(flag.CommandLine, &opts.verify)
	bindLifecycleFlags(flag.CommandLine, &opts.lifecycle)

	zapOpts := zap.Options{}
	zapOpts.BindFlags(flag.CommandLine)
	flag.Parse()

	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&zapOpts)))

	if opts.namespace == "" {
		return errors.New("--namespace or $POD_NAMESPACE is required")
	}

	if err := pgprovision.ValidateConnectionLimit(opts.tenantDBConnectionLimit); err != nil {
		return fmt.Errorf("--tenant-db-connection-limit: %w", err)
	}

	if errs := validation.IsDNS1123Subdomain(opts.serviceAccount); len(errs) > 0 {
		return fmt.Errorf("--service-account %q: %s", opts.serviceAccount, strings.Join(errs, "; "))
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

	if err := gatewayv1.Install(scheme); err != nil {
		return nil, fmt.Errorf("register gateway API types: %w", err)
	}

	return scheme, nil
}

// gatewayAPIInstalled reports whether the API server serves HTTPRoute in
// gateway.networking.k8s.io/v1. A missing group is not an error: the
// operator still starts and RouteReady reports GatewayAPIUnavailable.
func gatewayAPIInstalled(cfg *rest.Config) (bool, error) {
	dc, err := discovery.NewDiscoveryClientForConfig(cfg)
	if err != nil {
		return false, fmt.Errorf("create discovery client: %w", err)
	}

	resources, err := dc.ServerResourcesForGroupVersion(gatewayv1.GroupVersion.String())
	if apierrors.IsNotFound(err) {
		return false, nil
	}

	if err != nil {
		return false, fmt.Errorf("discover %s: %w", gatewayv1.GroupVersion, err)
	}

	for _, r := range resources.APIResources {
		if r.Kind == controller.HTTPRouteGroupKind.Kind {
			return true, nil
		}
	}

	return false, nil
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

	gateway, err := opts.instance.routeGateway()
	if err != nil {
		return err
	}

	verifyConfig, verifyEnabled, err := opts.verify.config()
	if err != nil {
		return err
	}

	lifecycle, err := opts.lifecycle.config()
	if err != nil {
		return err
	}

	restConfig := ctrl.GetConfigOrDie()

	watchRoutes, err := gatewayAPIInstalled(restConfig)
	if err != nil {
		return err
	}

	if !watchRoutes {
		ctrl.Log.WithName("setup").Info("Gateway API not installed; RouteReady reports GatewayAPIUnavailable "+
			"and HTTPRoutes are watched once the API is discovered",
			"groupVersion", gatewayv1.GroupVersion.String())
	}

	mgr, err := ctrl.NewManager(restConfig, ctrl.Options{
		Scheme:                        scheme,
		Metrics:                       metricsserver.Options{BindAddress: opts.metricsAddr},
		HealthProbeBindAddress:        opts.probeAddr,
		LeaderElection:                opts.leaderElect,
		LeaderElectionID:              leaderElectionID,
		LeaderElectionNamespace:       opts.namespace,
		LeaderElectionReleaseOnCancel: true,
		Cache:                         managerCacheOptions(),
		Client:                        managerClientOptions(),
	})
	if err != nil {
		return fmt.Errorf("create manager: %w", err)
	}

	allocator, err := ipam.NewAllocator(mgr.GetAPIReader(), mgr.GetClient(),
		types.NamespacedName{Namespace: opts.namespace, Name: opts.ledgerName},
		ipam.WithQuarantine(lifecycle.PrefixQuarantine))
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
		SignIn:                  signin.NewChecker(),
		Executor:                executor,
		RouteGateway:            gateway,
		GatewayControllerName:   opts.instance.gatewayControllerName,
		WatchRoutes:             watchRoutes,
		OperatorServiceAccount:  types.NamespacedName{Namespace: opts.namespace, Name: opts.serviceAccount},
		TenantDBConnectionLimit: opts.tenantDBConnectionLimit,
		Lifecycle:               lifecycle,
	}
	if err := reconciler.SetupWithManager(mgr); err != nil {
		return fmt.Errorf("set up tenant controller: %w", err)
	}

	warnIfNamespaceGuardBroken(mgr.GetAPIReader())

	if verifyEnabled {
		if err := addVerifyServer(mgr, opts.verify.addr, verifyConfig); err != nil {
			return err
		}
	} else {
		ctrl.Log.WithName("setup").Info("DERP client verification disabled (--verify-addr=0); the shared derper fails closed")
	}

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		return fmt.Errorf("add health check: %w", err)
	}

	if err := addReadyChecks(mgr, opts.verify.addr, verifyEnabled); err != nil {
		return err
	}

	ctrl.Log.WithName("setup").Info("starting manager", "namespace", opts.namespace,
		"pool", allocator.Pool().Fingerprint(), "postgresAdminSecret", adminSecret.String(),
		"baseDomain", instance.BaseDomain, "headscaleImage", instance.Image,
		"allowedImageRepositories", instance.AllowedImageRepositories,
		"gateway", gateway.String(), "watchRoutes", watchRoutes,
		"deletionGracePeriod", lifecycle.DeletionGracePeriod.String(),
		"prefixQuarantine", lifecycle.PrefixQuarantine.String())

	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		return fmt.Errorf("run manager: %w", err)
	}

	return nil
}

// managerCacheOptions restricts every informer to objects the operator
// labels (final review W-02). Tenants are the only exception: they are not
// labelled, and the reconciler and /verify read them from the cache. The
// default selector also covers HTTPRoutes, whose informer may only be
// created after the Gateway API is discovered (D-02), and any type a later
// change reads through the cached client by mistake. The reconciler reads
// namespaces and NetworkPolicies it may not own through the API reader.
func managerCacheOptions() cache.Options {
	managed := labels.SelectorFromSet(labels.Set{tenancyv1alpha1.LabelManagedBy: tenancyv1alpha1.ManagedByValue})

	return cache.Options{
		DefaultLabelSelector: managed,
		ByObject: map[client.Object]cache.ByObject{
			&tenancyv1alpha1.Tenant{}: {Label: labels.Everything()},
		},
	}
}

// managerClientOptions makes the cached client read Secrets and ConfigMaps
// straight from the API server, so no Secret or ConfigMap informer is ever
// created (W-02): a cluster-wide one would need list/watch on every Secret,
// which the shipped RBAC does not grant and must not. The operator reads
// exactly two objects of these kinds in its own namespace (the admin Secret
// and the address ledger) plus its tenant Secrets, all by name.
func managerClientOptions() client.Options {
	return client.Options{
		Cache: &client.CacheOptions{
			DisableFor: []client.Object{&corev1.Secret{}, &corev1.ConfigMap{}},
		},
	}
}

// guardCheckTimeout bounds the start-up read of the namespace delete guard.
const guardCheckTimeout = 10 * time.Second

// warnIfNamespaceGuardBroken checks, once at start, the admission policy
// and binding that every tenant purge checks before it deletes anything
// (security review R-03). A failure is logged, never fatal: the operator
// still provisions tenants, and each purge fails closed on the same check
// until the guard is fixed. The reader is uncached and works before the
// manager starts.
func warnIfNamespaceGuardBroken(reader client.Reader) {
	ctx, cancel := context.WithTimeout(context.Background(), guardCheckTimeout)
	defer cancel()

	if err := controller.CheckNamespaceDeleteGuard(ctx, reader); err != nil {
		ctrl.Log.WithName("setup").Error(err, "WARNING: namespace delete guard check failed; tenant purges will stop "+
			"before dropping anything until ValidatingAdmissionPolicy and binding "+controller.NamespaceIdentityPolicy+
			" are installed as shipped in deploy/base/admission")
	}
}

// readyCheckTimeout bounds each readiness check.
const readyCheckTimeout = time.Second

// addReadyChecks makes readiness mean "able to answer": the informer cache
// has synced (the /verify fan-out and the reconciler read Tenants from it)
// and, when enabled, the /verify listener accepts connections (final review
// W-03). /verify does not need leader election (verify.Server), so every
// replica becomes ready and serves it.
func addReadyChecks(mgr ctrl.Manager, verifyAddr string, verifyEnabled bool) error {
	if err := mgr.AddReadyzCheck("informer-cache", cacheSyncCheck(mgr.GetCache())); err != nil {
		return fmt.Errorf("add cache ready check: %w", err)
	}

	if !verifyEnabled {
		return nil
	}

	if err := mgr.AddReadyzCheck("verify-listener", listenerCheck(verifyAddr)); err != nil {
		return fmt.Errorf("add /verify ready check: %w", err)
	}

	return nil
}

// cacheSyncer is the part of cache.Cache cacheSyncCheck needs.
type cacheSyncer interface {
	WaitForCacheSync(ctx context.Context) bool
}

// cacheSyncCheck passes once the informer cache has synced.
func cacheSyncCheck(c cacheSyncer) healthz.Checker {
	return func(req *http.Request) error {
		ctx, cancel := context.WithTimeout(req.Context(), readyCheckTimeout)
		defer cancel()

		if !c.WaitForCacheSync(ctx) {
			return errors.New("informer cache has not synced")
		}

		return nil
	}
}

// listenerCheck passes when a TCP connection to addr succeeds. An address
// without a host, or with an unspecified one, is dialled on loopback.
func listenerCheck(addr string) healthz.Checker {
	host, port, err := net.SplitHostPort(addr)

	return func(req *http.Request) error {
		if err != nil {
			return fmt.Errorf("/verify address %q: %w", addr, err)
		}

		target := host
		if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
			target = "localhost"
		}

		ctx, cancel := context.WithTimeout(req.Context(), readyCheckTimeout)
		defer cancel()

		var d net.Dialer

		conn, dialErr := d.DialContext(ctx, "tcp", net.JoinHostPort(target, port))
		if dialErr != nil {
			return fmt.Errorf("/verify listener %s is not accepting connections: %w", addr, dialErr)
		}

		return conn.Close()
	}
}

// addVerifyServer adds the /verify fan-out as its own Runnable. It reads
// Ready Tenants from the manager's cache, which the Tenant controller
// already populates, and registers its metrics with controller-runtime's
// registry so they are served on the metrics endpoint.
func addVerifyServer(mgr ctrl.Manager, addr string, cfg verify.Config) error {
	metrics, err := verify.NewMetrics(ctrlmetrics.Registry)
	if err != nil {
		return err
	}

	log := ctrl.Log.WithName("verify")

	fanout, err := verify.NewFanout(verify.KubeTenantLister{Reader: mgr.GetClient()}, nil, cfg, metrics, log)
	if err != nil {
		return fmt.Errorf("create /verify fan-out: %w", err)
	}

	if err := mgr.Add(verify.NewServer(addr, fanout, log)); err != nil {
		return fmt.Errorf("add /verify server: %w", err)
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
