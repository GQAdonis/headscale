package main

import (
	"flag"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"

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
