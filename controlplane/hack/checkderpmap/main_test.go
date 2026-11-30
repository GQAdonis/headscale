package main

import (
	"encoding/json"
	"net/netip"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/juanfont/headscale/controlplane/internal/hsconfig"
)

func renderedConfigMapJSON(t *testing.T) string {
	t.Helper()

	r, err := hsconfig.Render(hsconfig.Params{
		Tenant:             "alpha",
		ServerURL:          "https://alpha.know-me.tools",
		MagicDNSBaseDomain: "alpha.ts.know-me.tools",
		IPv4Prefix:         netip.MustParsePrefix("100.64.4.0/22"),
		IPv6Prefix:         netip.MustParsePrefix("fd7a:115c:a1e0:2::/64"),
		DERP:               hsconfig.DefaultDERPRegion("know-me.tools"),
	})
	require.NoError(t, err)

	b, err := json.Marshal(map[string]any{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata":   map[string]string{"name": "headscale-config", "namespace": "tenant-alpha"},
		"data":       r.Files(),
	})
	require.NoError(t, err)

	return string(b)
}

func TestRunAcceptsRenderedConfigMap(t *testing.T) {
	require.NoError(t, run(strings.NewReader(renderedConfigMapJSON(t)), "derp.know-me.tools"))
}

func TestRunRejects(t *testing.T) {
	require.ErrorIs(t, run(strings.NewReader(renderedConfigMapJSON(t)), "derp.example.org"), hsconfig.ErrDERPConfig)
	require.Error(t, run(strings.NewReader(`{"kind":"Secret","data":{}}`), "derp.know-me.tools"))
	require.Error(t, run(strings.NewReader(`not yaml: [`), "derp.know-me.tools"))
}
