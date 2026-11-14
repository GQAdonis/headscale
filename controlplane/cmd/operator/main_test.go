package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/controller"
	"github.com/juanfont/headscale/controlplane/internal/verify"
	"github.com/juanfont/headscale/controlplane/internal/workload"
)

func TestParseSecretRef(t *testing.T) {
	tests := []struct {
		name     string
		ref      string
		expected types.NamespacedName
		wantErr  bool
	}{
		{name: "bare name uses operator namespace", ref: "postgres-admin", expected: types.NamespacedName{Namespace: "controlplane-system", Name: "postgres-admin"}},
		{name: "namespaced", ref: "db/admin", expected: types.NamespacedName{Namespace: "db", Name: "admin"}},
		{name: "empty", ref: "", wantErr: true},
		{name: "empty name", ref: "db/", wantErr: true},
		{name: "inline credentials are not a reference", ref: "postgres://user:pass@host/db", wantErr: true},
		{name: "uppercase", ref: "Admin", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseSecretRef(tt.ref, "controlplane-system")
			if tt.wantErr {
				require.Error(t, err)

				if tt.ref != "" {
					require.NotContains(t, err.Error(), tt.ref, "the flag value must not be echoed")
				}

				return
			}

			require.NoError(t, err)
			require.Equal(t, tt.expected, got)
		})
	}
}

// testImage is a digest-pinned image reference of the shape the e2e harness
// passes; the digest is not a real image.
const testImage = "localhost/headscale-dev@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// flagDefaults returns the instance options exactly as the flag defaults
// leave them, without --headscale-image.
func flagDefaults(t *testing.T) instanceOptions {
	t.Helper()

	fs := flag.NewFlagSet("test", flag.ContinueOnError)

	var o instanceOptions
	bindInstanceFlags(fs, &o)
	require.NoError(t, fs.Parse(nil))

	return o
}

// defaultInstanceOptions is flagDefaults plus the required image.
func defaultInstanceOptions(t *testing.T) instanceOptions {
	t.Helper()

	o := flagDefaults(t)
	o.image = testImage

	return o
}

// Operator decision 2026-11-11: there is no default image, and the
// operator refuses to start without one.
func TestHeadscaleImageIsRequired(t *testing.T) {
	o := flagDefaults(t)
	require.Empty(t, o.image, "--headscale-image must not have a default")

	_, err := o.instanceConfig("controlplane-system")
	require.ErrorContains(t, err, "--headscale-image is required")
}

func TestInstanceFlagDefaults(t *testing.T) {
	cfg, err := defaultInstanceOptions(t).instanceConfig("controlplane-system")
	require.NoError(t, err)

	require.Equal(t, "know-me.tools", cfg.BaseDomain)
	require.Equal(t, testImage, cfg.Image)
	require.Equal(t, "derp.know-me.tools", cfg.DERP.Hostname)
	require.Equal(t, 3478, cfg.DERP.STUNPort)
	require.Equal(t, 443, cfg.DERP.DERPPort)
	require.Equal(t, "controlplane-system", cfg.Network.Operator.Namespace)
	require.Equal(t, "controlplane-postgres", cfg.Network.Postgres.Namespace)
	require.Equal(t, map[string]string{"tenancy.know-me.tools/metrics-scraper": "true"}, cfg.Network.MonitoringNamespaceLabels)
	require.Equal(t, "90d", cfg.APIKeyExpiration)
	require.Equal(t, 24*time.Hour, cfg.PreAuthKeyExpiration)

	// The Gateway seam: only the Envoy proxy pods of envoy-gateway-system/tenants.
	require.Equal(t, "envoy-gateway-system", cfg.Network.Gateway.Namespace)
	require.Equal(t, map[string]string{
		"gateway.envoyproxy.io/owning-gateway-name":      "tenants",
		"gateway.envoyproxy.io/owning-gateway-namespace": "envoy-gateway-system",
	}, cfg.Network.Gateway.PodLabels)
}

func TestRouteGatewayFlags(t *testing.T) {
	ref, err := defaultInstanceOptions(t).routeGateway()
	require.NoError(t, err)
	require.Equal(t, workload.GatewayRef{Namespace: "envoy-gateway-system", Name: "tenants", Listener: "https"}, ref)

	for _, tt := range []struct {
		name       string
		gateway    string
		listener   string
		controller string
	}{
		{name: "no namespace", gateway: "tenants", listener: "https"},
		{name: "empty name", gateway: "envoy-gateway-system/", listener: "https"},
		{name: "bad namespace", gateway: "Envoy/tenants", listener: "https"},
		{name: "empty listener", gateway: "envoy-gateway-system/tenants", listener: ""},
		{name: "empty controller name", gateway: "envoy-gateway-system/tenants", listener: "https", controller: "-"},
		{name: "controller name without path", gateway: "envoy-gateway-system/tenants", listener: "https", controller: "example.com"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			o := defaultInstanceOptions(t)
			o.gatewayRef, o.gatewayListener = tt.gateway, tt.listener
			switch tt.controller {
			case "":
			case "-":
				o.gatewayControllerName = ""
			default:
				o.gatewayControllerName = tt.controller
			}

			_, err := o.routeGateway()
			require.Error(t, err)
		})
	}
}

func TestInstanceFlagsRejectInvalid(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*instanceOptions)
	}{
		{name: "unpinned image", mutate: func(o *instanceOptions) { o.image = "localhost/headscale-dev:latest" }},
		{name: "base domain", mutate: func(o *instanceOptions) { o.baseDomain = "localhost" }},
		{name: "api key expiration", mutate: func(o *instanceOptions) { o.apiKeyExpiration = "forever" }},
		{name: "preauth expiration", mutate: func(o *instanceOptions) { o.preAuthKeyExpiration = 0 }},
		{name: "storage size", mutate: func(o *instanceOptions) { o.storageSize = "lots" }},
		{name: "empty monitoring selector", mutate: func(o *instanceOptions) { o.monitoringNamespaceSelector = "" }},
		{name: "bad selector", mutate: func(o *instanceOptions) { o.gatewayPodSelector = "a b=c" }},
		{name: "derp region", mutate: func(o *instanceOptions) { o.derpRegionID = 1 }},
		{name: "derp stun port", mutate: func(o *instanceOptions) { o.derpSTUNPort = 0 }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := defaultInstanceOptions(t)
			tt.mutate(&o)

			_, err := o.instanceConfig("controlplane-system")
			require.Error(t, err)
		})
	}
}

func TestBaseDomainFlagDrivesDERPHostname(t *testing.T) {
	o := defaultInstanceOptions(t)
	o.baseDomain = "example.org"

	cfg, err := o.instanceConfig("controlplane-system")
	require.NoError(t, err)
	require.Equal(t, "derp.example.org", cfg.DERP.Hostname)
}

func verifyFlagDefaults(t *testing.T) verifyOptions {
	t.Helper()

	fs := flag.NewFlagSet("test", flag.ContinueOnError)

	var o verifyOptions
	bindVerifyFlags(fs, &o)
	require.NoError(t, fs.Parse(nil))

	return o
}

// Task 5.1: the /verify listener defaults to :8081 with bounds below the
// derper's 5 s verify timeout.
func TestVerifyFlagDefaults(t *testing.T) {
	o := verifyFlagDefaults(t)
	require.Equal(t, ":8081", o.addr)

	cfg, enabled, err := o.config()
	require.NoError(t, err)
	require.True(t, enabled)
	require.Equal(t, verify.DefaultConfig(), cfg)
	require.Less(t, cfg.Deadline, verify.DerperVerifyTimeout)
}

func TestVerifyFlagsDisable(t *testing.T) {
	o := verifyFlagDefaults(t)
	o.addr = "0"

	_, enabled, err := o.config()
	require.NoError(t, err)
	require.False(t, enabled)
}

func TestVerifyFlagsRejectInvalid(t *testing.T) {
	for name, mutate := range map[string]func(*verifyOptions){
		"deadline at derper timeout":    func(o *verifyOptions) { o.deadline = 5 * time.Second },
		"tenant timeout above deadline": func(o *verifyOptions) { o.tenantTimeout = o.deadline + time.Second },
		"zero concurrency":              func(o *verifyOptions) { o.concurrency = 0 },
		"long cache TTL":                func(o *verifyOptions) { o.cacheTTL = time.Hour },
		"zero global in-flight":         func(o *verifyOptions) { o.globalInflight = 0 },
		"zero per-source rate":          func(o *verifyOptions) { o.perSourceRate = 0 },
		"zero per-source burst":         func(o *verifyOptions) { o.perSourceBurst = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			o := verifyFlagDefaults(t)
			mutate(&o)

			_, _, err := o.config()
			require.ErrorIs(t, err, verify.ErrInvalidConfig)
		})
	}
}

// Final review W-04: zero expirations are refused in every unit and the
// error names the flag; positive ones are accepted.
func TestAPIKeyExpirationMustBePositive(t *testing.T) {
	for _, value := range []string{"0d", "0s", "0ms", "0h0m", "00d", "0y0w"} {
		t.Run("refuses "+value, func(t *testing.T) {
			o := defaultInstanceOptions(t)
			o.apiKeyExpiration = value

			_, err := o.instanceConfig("controlplane-system")
			require.ErrorContains(t, err, "--api-key-expiration")
			require.ErrorContains(t, err, "greater than zero")
		})
	}

	for _, value := range []string{"90d", "1h", "0d1h", "720h", "1ms"} {
		t.Run("accepts "+value, func(t *testing.T) {
			o := defaultInstanceOptions(t)
			o.apiKeyExpiration = value

			cfg, err := o.instanceConfig("controlplane-system")
			require.NoError(t, err)
			require.Equal(t, value, cfg.APIKeyExpiration)
		})
	}
}

// Final review W-02: every informer is restricted to operator-labelled
// objects except Tenants, and Secrets and ConfigMaps never get one.
func TestManagerCacheOptions(t *testing.T) {
	opts := managerCacheOptions()

	managed := labels.Set{tenancyv1alpha1.LabelManagedBy: tenancyv1alpha1.ManagedByValue}
	require.NotNil(t, opts.DefaultLabelSelector)
	require.True(t, opts.DefaultLabelSelector.Matches(managed))
	require.False(t, opts.DefaultLabelSelector.Matches(labels.Set{}), "unlabelled objects must not be cached")
	require.False(t, opts.DefaultLabelSelector.Matches(labels.Set{"app": "x"}))

	require.Len(t, opts.ByObject, 1, "only Tenants are exempt from the default selector")

	for obj, by := range opts.ByObject {
		require.IsType(t, &tenancyv1alpha1.Tenant{}, obj)
		require.True(t, by.Label.Empty(), "Tenants are not labelled and must all be cached")
	}
}

func TestManagerClientOptionsBypassCacheForSecretsAndConfigMaps(t *testing.T) {
	opts := managerClientOptions()
	require.NotNil(t, opts.Cache)

	kinds := make([]string, 0, len(opts.Cache.DisableFor))
	for _, obj := range opts.Cache.DisableFor {
		kinds = append(kinds, fmt.Sprintf("%T", obj))
	}

	require.ElementsMatch(t, []string{"*v1.Secret", "*v1.ConfigMap"}, kinds)
}

// Final review W-03: /verify runs on every replica, not only the leader.
func TestVerifyServerIsNotLeaderElected(t *testing.T) {
	srv := verify.NewServer(":0", http.NotFoundHandler(), logr.Discard())

	var runnable manager.Runnable = srv

	le, ok := runnable.(manager.LeaderElectionRunnable)
	require.True(t, ok)
	require.False(t, le.NeedLeaderElection())
}

// Final review W-03: readiness follows the /verify listener.
func TestListenerCheck(t *testing.T) {
	var lc net.ListenConfig

	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)

	_, port, err := net.SplitHostPort(ln.Addr().String())
	require.NoError(t, err)

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/readyz", nil)

	for _, addr := range []string{":" + port, "127.0.0.1:" + port, "0.0.0.0:" + port} {
		require.NoError(t, listenerCheck(addr)(req), "listener bound, addr %s", addr)
	}

	require.NoError(t, ln.Close())
	require.Error(t, listenerCheck(":"+port)(req), "a closed listener must fail readiness")
	require.Error(t, listenerCheck("no-port")(req))
}

type fakeSyncer struct{ synced bool }

func (f fakeSyncer) WaitForCacheSync(context.Context) bool { return f.synced }

func TestCacheSyncCheck(t *testing.T) {
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/readyz", nil)

	require.NoError(t, cacheSyncCheck(fakeSyncer{synced: true})(req))
	require.Error(t, cacheSyncCheck(fakeSyncer{synced: false})(req))
}

// lifecycleFlags parses args with only the lifecycle flags bound, so every
// case exercises the real flag names and defaults.
func lifecycleFlags(t *testing.T, args ...string) lifecycleOptions {
	t.Helper()

	fs := flag.NewFlagSet("test", flag.ContinueOnError)

	var o lifecycleOptions
	bindLifecycleFlags(fs, &o)
	require.NoError(t, fs.Parse(args))

	return o
}

// extend-tenant-lifecycle-api, scenario "Defaults": 168h grace, 720h
// quarantine.
func TestLifecycleFlagDefaults(t *testing.T) {
	cfg, err := lifecycleFlags(t).config()
	require.NoError(t, err)
	require.Equal(t, 168*time.Hour, cfg.DeletionGracePeriod)
	require.Equal(t, 720*time.Hour, cfg.PrefixQuarantine)
	require.Equal(t, controller.LifecycleConfig{
		DeletionGracePeriod: controller.DefaultDeletionGracePeriod,
		PrefixQuarantine:    controller.DefaultPrefixQuarantine,
	}, cfg)
}

// Scenario "Zero grace period refused": zero and negative values are
// refused and the error names the flag.
func TestDeletionGracePeriodMustBePositive(t *testing.T) {
	for _, value := range []string{"0", "0s", "0h0m", "0d", "-1h", "-1s", "-7d"} {
		t.Run("refuses "+value, func(t *testing.T) {
			_, err := lifecycleFlags(t, "--deletion-grace-period="+value).config()
			require.ErrorContains(t, err, "--deletion-grace-period")
			require.ErrorContains(t, err, "greater than zero")
		})
	}

	for value, expected := range map[string]time.Duration{
		"90s":   90 * time.Second,
		"7d":    168 * time.Hour,
		"1w":    168 * time.Hour,
		"1d12h": 36 * time.Hour,
		"1ms":   time.Millisecond,
	} {
		t.Run("accepts "+value, func(t *testing.T) {
			cfg, err := lifecycleFlags(t, "--deletion-grace-period="+value).config()
			require.NoError(t, err)
			require.Equal(t, expected, cfg.DeletionGracePeriod)
		})
	}
}

// Scenarios "Negative quarantine refused" and "Zero quarantine accepted".
func TestPrefixQuarantineMustNotBeNegative(t *testing.T) {
	for _, value := range []string{"-1h", "-1s", "-30d"} {
		t.Run("refuses "+value, func(t *testing.T) {
			_, err := lifecycleFlags(t, "--prefix-quarantine="+value).config()
			require.ErrorContains(t, err, "--prefix-quarantine")
			require.ErrorContains(t, err, "must not be negative")
		})
	}

	for _, value := range []string{"0", "0s", "0h", "0d", "0h0m"} {
		t.Run("accepts "+value, func(t *testing.T) {
			cfg, err := lifecycleFlags(t, "--prefix-quarantine="+value).config()
			require.NoError(t, err)
			require.Zero(t, cfg.PrefixQuarantine)
		})
	}

	cfg, err := lifecycleFlags(t, "--prefix-quarantine=30d").config()
	require.NoError(t, err)
	require.Equal(t, 720*time.Hour, cfg.PrefixQuarantine)
}

// Malformed values are refused by the parser, and the error still names
// the flag.
func TestLifecycleFlagsRejectMalformed(t *testing.T) {
	for _, value := range []string{"", "forever", "1.5h", "h", "--1h", "1h-", "99999999999999999999y"} {
		t.Run("grace "+value, func(t *testing.T) {
			_, err := lifecycleFlags(t, "--deletion-grace-period="+value).config()
			require.ErrorContains(t, err, "--deletion-grace-period")
		})

		t.Run("quarantine "+value, func(t *testing.T) {
			_, err := lifecycleFlags(t, "--prefix-quarantine="+value).config()
			require.ErrorContains(t, err, "--prefix-quarantine")
		})
	}
}

func TestParseHeadscaleDurationOverflow(t *testing.T) {
	_, err := parseHeadscaleDuration("300y")
	require.ErrorContains(t, err, "out of range")

	got, err := parseHeadscaleDuration("292y")
	require.NoError(t, err)
	require.Equal(t, 292*365*24*time.Hour, got)
}

// Threat model L14: --allowed-image-repositories defaults to the
// repository of --headscale-image.
func TestAllowedImageRepositoriesDefault(t *testing.T) {
	cfg, err := defaultInstanceOptions(t).instanceConfig("controlplane-system")
	require.NoError(t, err)
	require.Equal(t, []string{"localhost/headscale-dev"}, cfg.AllowedImageRepositories)

	o := defaultInstanceOptions(t)
	o.image = "registry.local:5000/team/headscale:v0.30.0@sha256:" + strings.Repeat("c", 64)

	cfg, err = o.instanceConfig("controlplane-system")
	require.NoError(t, err)
	require.Equal(t, []string{"registry.local:5000/team/headscale"}, cfg.AllowedImageRepositories,
		"the default is the repository before @, minus the :tag, keeping the registry port")
}

func TestAllowedImageRepositoriesFlag(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		expected []string
		wantErr  bool
	}{
		{name: "unset", args: nil, expected: []string{"localhost/headscale-dev"}},
		{name: "single", args: []string{"--allowed-image-repositories=ghcr.io/org/headscale"}, expected: []string{"ghcr.io/org/headscale"}},
		{
			name:     "list with spaces and prefix",
			args:     []string{"--allowed-image-repositories= ghcr.io/org/ , localhost/headscale-dev"},
			expected: []string{"ghcr.io/org/", "localhost/headscale-dev"},
		},
		{name: "empty entry", args: []string{"--allowed-image-repositories=ghcr.io/org/headscale,"}, wantErr: true},
		{name: "tag", args: []string{"--allowed-image-repositories=ghcr.io/org/headscale:v1"}, wantErr: true},
		{name: "digest", args: []string{"--allowed-image-repositories=ghcr.io/org/headscale@sha256:" + strings.Repeat("a", 64)}, wantErr: true},
		{name: "uppercase", args: []string{"--allowed-image-repositories=GHCR.io/org"}, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fs := flag.NewFlagSet("test", flag.ContinueOnError)

			var o instanceOptions
			bindInstanceFlags(fs, &o)
			require.NoError(t, fs.Parse(tt.args))

			o.image = testImage

			cfg, err := o.instanceConfig("controlplane-system")
			if tt.wantErr {
				require.ErrorContains(t, err, "--allowed-image-repositories")

				return
			}

			require.NoError(t, err)
			require.Equal(t, tt.expected, cfg.AllowedImageRepositories)
		})
	}
}
