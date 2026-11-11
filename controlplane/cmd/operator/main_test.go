package main

import (
	"flag"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"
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

func defaultInstanceOptions(t *testing.T) instanceOptions {
	t.Helper()

	fs := flag.NewFlagSet("test", flag.ContinueOnError)

	var o instanceOptions
	bindInstanceFlags(fs, &o)
	require.NoError(t, fs.Parse(nil))

	return o
}

func TestInstanceFlagDefaults(t *testing.T) {
	cfg, err := defaultInstanceOptions(t).instanceConfig("controlplane-system")
	require.NoError(t, err)

	require.Equal(t, "know-me.tools", cfg.BaseDomain)
	require.Contains(t, cfg.Image, "@sha256:")
	require.Equal(t, "derp.know-me.tools", cfg.DERP.Hostname)
	require.Equal(t, "controlplane-system", cfg.Network.Operator.Namespace)
	require.Equal(t, "controlplane-postgres", cfg.Network.Postgres.Namespace)
	require.Equal(t, map[string]string{"tenancy.know-me.tools/metrics-scraper": "true"}, cfg.Network.MonitoringNamespaceLabels)
	require.Equal(t, "90d", cfg.APIKeyExpiration)
	require.Equal(t, 24*time.Hour, cfg.PreAuthKeyExpiration)
}

func TestInstanceFlagsRejectInvalid(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*instanceOptions)
	}{
		{name: "unpinned image", mutate: func(o *instanceOptions) { o.image = "ghcr.io/juanfont/headscale:0.29.7" }},
		{name: "base domain", mutate: func(o *instanceOptions) { o.baseDomain = "localhost" }},
		{name: "api key expiration", mutate: func(o *instanceOptions) { o.apiKeyExpiration = "forever" }},
		{name: "preauth expiration", mutate: func(o *instanceOptions) { o.preAuthKeyExpiration = 0 }},
		{name: "storage size", mutate: func(o *instanceOptions) { o.storageSize = "lots" }},
		{name: "empty monitoring selector", mutate: func(o *instanceOptions) { o.monitoringNamespaceSelector = "" }},
		{name: "bad selector", mutate: func(o *instanceOptions) { o.gatewayPodSelector = "a b=c" }},
		{name: "derp region", mutate: func(o *instanceOptions) { o.derpRegionID = 1 }},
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
