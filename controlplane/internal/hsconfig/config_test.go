package hsconfig

import (
	"flag"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

// Run `go test ./internal/hsconfig -update` to rewrite the golden files
// after an intended rendering change, then review the diff.
var update = flag.Bool("update", false, "rewrite golden files")

func alphaParams() Params {
	return Params{
		Tenant:             "alpha",
		ServerURL:          "https://alpha.know-me.tools",
		MagicDNSBaseDomain: "alpha.ts.know-me.tools",
		IPv4Prefix:         netip.MustParsePrefix("100.64.4.0/22"),
		IPv6Prefix:         netip.MustParsePrefix("fd7a:115c:a1e0:2::/64"),
		DERP:               DefaultDERPRegion("know-me.tools"),
	}
}

func requireGolden(t *testing.T, name string, got []byte) {
	t.Helper()

	path := filepath.Join("testdata", name)

	if *update {
		require.NoError(t, os.WriteFile(path, got, 0o600))
	}

	want, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, string(want), string(got), "golden %s differs; rerun with -update if intended", name)
}

// Spec "Rendered tenant configuration / Config for alpha".
func TestRenderAlphaGolden(t *testing.T) {
	r, err := Render(alphaParams())
	require.NoError(t, err)

	requireGolden(t, "alpha-config.golden.yaml", r.Config)
	requireGolden(t, "alpha-derp.golden.yaml", r.DERPMap)
}

func signInParams() Params {
	p := alphaParams()
	p.SignIn = &SignIn{Issuer: "https://oauth.example.com", ClientID: "alpha", AllowedEmails: []string{"sam@example.com"}}

	return p
}

// Spec "Sign-in with an account": the secret is a file reference, only
// verified addresses count and PKCE is on.
func TestRenderSignInGolden(t *testing.T) {
	r, err := Render(signInParams())
	require.NoError(t, err)

	requireGolden(t, "alpha-signin-config.golden.yaml", r.Config)
}

// Without rules the policy mode stays as it was, so tenants that set none
// are not restarted by them.
func TestRenderPolicyMode(t *testing.T) {
	p := alphaParams()
	off, err := Render(p)
	require.NoError(t, err)
	require.Contains(t, string(off.Config), "policy:\n  mode: file\n")

	p.AccessRules = true
	on, err := Render(p)
	require.NoError(t, err)
	require.Contains(t, string(on.Config), "policy:\n  mode: database\n")
}

// headscale would admit everyone with empty lists and need a match in both
// with two, so neither is ever rendered.
func TestRenderRefusesOpenSignIn(t *testing.T) {
	for _, change := range []func(*SignIn){
		func(s *SignIn) { s.AllowedEmails = nil },
		func(s *SignIn) { s.AllowedDomains = []string{"example.com"} },
		func(s *SignIn) { s.Issuer = "" },
		func(s *SignIn) { s.ClientID = "" },
	} {
		p := signInParams()
		change(p.SignIn)

		_, err := Render(p)
		require.ErrorIs(t, err, ErrInvalidParams)
	}
}

// The same scenario asserted on parsed values, independent of formatting.
func TestRenderAlphaSemantics(t *testing.T) {
	r, err := Render(alphaParams())
	require.NoError(t, err)

	var cfg map[string]any
	require.NoError(t, yaml.Unmarshal(r.Config, &cfg))

	require.Equal(t, "https://alpha.know-me.tools", cfg["server_url"])
	require.Equal(t, "0.0.0.0:8080", cfg["listen_addr"])
	require.Equal(t, "0.0.0.0:9090", cfg["metrics_listen_addr"])
	require.Equal(t, "100.64.4.0/22", nested(t, cfg, "prefixes", "v4"))
	require.Equal(t, "fd7a:115c:a1e0:2::/64", nested(t, cfg, "prefixes", "v6"))
	require.Equal(t, "sequential", nested(t, cfg, "prefixes", "allocation"))
	require.Equal(t, true, nested(t, cfg, "dns", "magic_dns"))
	require.Equal(t, "alpha.ts.know-me.tools", nested(t, cfg, "dns", "base_domain"))
	require.Equal(t, NoisePrivateKeyPath, nested(t, cfg, "noise", "private_key_path"))
	require.True(t, strings.HasPrefix(NoisePrivateKeyPath, DataDir+"/"), "the noise key must live on the PVC")
	require.Equal(t, false, nested(t, cfg, "derp", "server", "enabled"), "embedded DERP must be disabled")
	require.Empty(t, nested(t, cfg, "derp", "urls"), "public DERP maps must not be fetched")
	require.Equal(t, []any{"/etc/headscale/derp.yaml"}, nested(t, cfg, "derp", "paths"))
	require.Equal(t, "postgres", nested(t, cfg, "database", "type"))
	require.Equal(t, SocketPath, cfg["unix_socket"])
	require.Equal(t, "0770", cfg["unix_socket_permission"], "headscale requires a quoted octal string")

	for key := range cfg {
		require.NotContains(t, key, "grpc", "gRPC is removed upstream; no grpc keys may be rendered")
	}

	// Spec "Tenant DERP map / Rendered DERP map": exactly one region, one
	// node at derp.know-me.tools, HTTPS 443 and STUN 3478, no fixed IPs.
	var derp map[string]map[int]map[string]any
	require.NoError(t, yaml.Unmarshal(r.DERPMap, &derp))
	require.Len(t, derp["regions"], 1, "the shared region is the only region")
	region := derp["regions"][DefaultDERPRegionID]
	require.Equal(t, DefaultDERPRegionID, region["regionid"])
	nodes, ok := region["nodes"].([]any)
	require.True(t, ok)
	require.Len(t, nodes, 1)
	node, ok := nodes[0].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "derp.know-me.tools", node["hostname"])
	require.Equal(t, DefaultDERPRegionID, node["regionid"], "node regionid must match its region")
	require.Equal(t, 3478, node["stunport"])
	require.Equal(t, 443, node["derpport"])
	require.NotContains(t, node, "ipv4", "clients resolve the derper by DNS")
	require.NotContains(t, node, "ipv6", "clients resolve the derper by DNS")

	require.NoError(t, CheckDERPConfig(r.Files(), "derp.know-me.tools"))
}

func nested(t *testing.T, m map[string]any, path ...string) any {
	t.Helper()

	var cur any = m
	for _, p := range path {
		mm, ok := cur.(map[string]any)
		require.True(t, ok, "%v is not a mapping at %q", cur, p)
		cur = mm[p]
	}

	return cur
}

// Spec "No credentials in the ConfigMap": the rendered files contain no
// database connection settings beyond the type and the pool bounds, and no
// credential keys.
func TestRenderHasNoCredentials(t *testing.T) {
	r, err := Render(alphaParams())
	require.NoError(t, err)

	for name, body := range r.Files() {
		lower := strings.ToLower(body)
		for _, banned := range []string{"pass:", "password", "api_key", "apikey", "hskey-", "host:", "user:"} {
			require.NotContains(t, lower, banned, "%s must not carry %q", name, banned)
		}
	}

	var cfg map[string]any
	require.NoError(t, yaml.Unmarshal(r.Config, &cfg))

	pg, ok := nested(t, cfg, "database", "postgres").(map[string]any)
	require.True(t, ok)
	require.ElementsMatch(t, []string{"max_open_conns", "max_idle_conns"}, slices.Collect(maps.Keys(pg)),
		"database.postgres may carry pool bounds only")
}

// Review 6.4 H3: headscale's pool stays below the role's CONNECTION LIMIT,
// leaving one connection free (golden: limit 8 renders max_open_conns 7).
func TestRender_PoolBoundedByConnLimit(t *testing.T) {
	tests := []struct {
		limit            int
		maxOpen, maxIdle int
	}{
		{limit: 0, maxOpen: 7, maxIdle: 2}, // default limit 8
		{limit: 8, maxOpen: 7, maxIdle: 2},
		{limit: 2, maxOpen: 1, maxIdle: 1},
		{limit: 20, maxOpen: 19, maxIdle: 2},
	}

	for _, tt := range tests {
		p := alphaParams()
		p.DBConnectionLimit = tt.limit

		r, err := Render(p)
		require.NoError(t, err)

		var cfg map[string]any
		require.NoError(t, yaml.Unmarshal(r.Config, &cfg))
		require.Equal(t, tt.maxOpen, nested(t, cfg, "database", "postgres", "max_open_conns"), "limit %d", tt.limit)
		require.Equal(t, tt.maxIdle, nested(t, cfg, "database", "postgres", "max_idle_conns"), "limit %d", tt.limit)
	}

	golden, err := os.ReadFile(filepath.Join("testdata", "alpha-config.golden.yaml"))
	require.NoError(t, err)
	require.Contains(t, string(golden), "max_open_conns: 7\n")
}

// Spec "Unsafe server URL refused".
func TestRenderRefusesUnsafeServerURL(t *testing.T) {
	tests := []struct {
		name      string
		serverURL string
		base      string
		wantErr   error
	}{
		{name: "same host", serverURL: "https://alpha.know-me.tools", base: "alpha.know-me.tools", wantErr: ErrServerURLSame},
		{name: "subdomain", serverURL: "https://alpha.ts.know-me.tools", base: "ts.know-me.tools", wantErr: ErrServerURLSuffix},
		{name: "deep subdomain", serverURL: "https://hs.alpha.know-me.tools", base: "know-me.tools", wantErr: ErrServerURLSuffix},
		{name: "http scheme", serverURL: "http://alpha.know-me.tools", base: "alpha.ts.know-me.tools", wantErr: ErrServerURLInvalid},
		{name: "no host", serverURL: "https://", base: "alpha.ts.know-me.tools", wantErr: ErrServerURLInvalid},
		// W-20: non-canonical base domains are refused, not rendered.
		{name: "empty base domain", serverURL: "https://alpha.know-me.tools", base: "", wantErr: ErrBaseDomainInvalid},
		{name: "uppercase base domain", serverURL: "https://alpha.know-me.tools", base: "Alpha.TS.know-me.tools", wantErr: ErrBaseDomainInvalid},
		{name: "trailing-dot base domain", serverURL: "https://alpha.know-me.tools", base: "alpha.ts.know-me.tools.", wantErr: ErrBaseDomainInvalid},
		{name: "invalid characters", serverURL: "https://alpha.know-me.tools", base: "alpha_ts.know-me.tools", wantErr: ErrBaseDomainInvalid},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := alphaParams()
			p.ServerURL = tt.serverURL
			p.MagicDNSBaseDomain = tt.base

			_, err := Render(p)
			require.ErrorIs(t, err, tt.wantErr)
		})
	}
}

// CheckServerURL mirrors headscale's isSafeServerURL cases.
func TestCheckServerURL(t *testing.T) {
	tests := []struct {
		name      string
		serverURL string
		base      string
		wantErr   error
	}{
		{name: "tenant default", serverURL: "https://alpha.know-me.tools", base: "alpha.ts.know-me.tools"},
		{name: "unrelated domain", serverURL: "https://headscale.example.com", base: "tailnet.example.org"},
		{name: "base is subdomain of server", serverURL: "https://example.com", base: "ts.example.com"},
		{name: "suffix without dot is not a subdomain", serverURL: "https://evilknow-me.tools", base: "know-me.tools"},
		{name: "port ignored", serverURL: "https://alpha.know-me.tools:443", base: "alpha.know-me.tools", wantErr: ErrServerURLSame},
		{name: "same", serverURL: "https://know-me.tools", base: "know-me.tools", wantErr: ErrServerURLSame},
		{name: "suffix", serverURL: "https://a.b.know-me.tools", base: "b.know-me.tools", wantErr: ErrServerURLSuffix},
		// W-20: the server host is compared as DNS compares names, so
		// case and a trailing dot cannot hide an equal or nested host.
		{name: "uppercase host same", serverURL: "https://Know-Me.Tools", base: "know-me.tools", wantErr: ErrServerURLSame},
		{name: "trailing-dot host same", serverURL: "https://know-me.tools.", base: "know-me.tools", wantErr: ErrServerURLSame},
		{name: "uppercase host suffix", serverURL: "https://A.B.Know-Me.Tools", base: "b.know-me.tools", wantErr: ErrServerURLSuffix},
		{name: "empty base", serverURL: "https://alpha.know-me.tools", base: "", wantErr: ErrBaseDomainInvalid},
		{name: "uppercase base", serverURL: "https://alpha.know-me.tools", base: "Know-Me.Tools", wantErr: ErrBaseDomainInvalid},
		{name: "trailing-dot base", serverURL: "https://alpha.know-me.tools", base: "ts.know-me.tools.", wantErr: ErrBaseDomainInvalid},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckServerURL(tt.serverURL, tt.base)
			if tt.wantErr == nil {
				require.NoError(t, err)

				return
			}

			require.ErrorIs(t, err, tt.wantErr)
		})
	}
}

func TestCheckPrefixes(t *testing.T) {
	v6 := netip.MustParsePrefix("fd7a:115c:a1e0:2::/64")
	v4 := netip.MustParsePrefix("100.64.4.0/22")

	tests := []struct {
		name    string
		v4, v6  netip.Prefix
		wantErr error
	}{
		{name: "allocated", v4: v4, v6: v6},
		{name: "whole ranges", v4: netip.MustParsePrefix("100.64.0.0/10"), v6: netip.MustParsePrefix("fd7a:115c:a1e0::/48")},
		{name: "v4 outside CGNAT", v4: netip.MustParsePrefix("10.0.0.0/22"), v6: v6, wantErr: ErrPrefixOutOfRange},
		{name: "v4 wider than CGNAT", v4: netip.MustParsePrefix("100.0.0.0/8"), v6: v6, wantErr: ErrPrefixOutOfRange},
		{name: "v6 outside ULA", v4: v4, v6: netip.MustParsePrefix("fd00::/64"), wantErr: ErrPrefixOutOfRange},
		{name: "v4 host bits", v4: netip.MustParsePrefix("100.64.4.1/22"), v6: v6, wantErr: ErrPrefixInvalid},
		{name: "v4 missing", v6: v6, wantErr: ErrPrefixInvalid},
		{name: "families swapped", v4: v6, v6: v4, wantErr: ErrPrefixInvalid},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckPrefixes(tt.v4, tt.v6)
			if tt.wantErr == nil {
				require.NoError(t, err)

				return
			}

			require.ErrorIs(t, err, tt.wantErr)
		})
	}
}

func TestRenderRejectsBadInputs(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Params)
	}{
		{name: "nameserver not an IP", mutate: func(p *Params) { p.Nameservers = []string{"dns.example.com"} }},
		{name: "log level", mutate: func(p *Params) { p.LogLevel = "verbose" }},
		{name: "DERP region below 900", mutate: func(p *Params) { p.DERP.RegionID = 1 }},
		{name: "DERP hostname", mutate: func(p *Params) { p.DERP.Hostname = "derp know-me tools" }},
		{name: "DERP code", mutate: func(p *Params) { p.DERP.RegionCode = "Know Me" }},
		{name: "DERP port", mutate: func(p *Params) { p.DERP.STUNPort = 70000 }},
		{name: "DERP STUN port unset", mutate: func(p *Params) { p.DERP.STUNPort = 0 }},
		{name: "DERP STUN disabled", mutate: func(p *Params) { p.DERP.STUNPort = -1 }},
		{name: "DERP HTTPS port unset", mutate: func(p *Params) { p.DERP.DERPPort = 0 }},
		{name: "database connection limit below 2", mutate: func(p *Params) { p.DBConnectionLimit = 1 }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := alphaParams()
			tt.mutate(&p)

			_, err := Render(p)
			require.ErrorIs(t, err, ErrInvalidParams)
		})
	}
}

// The hash rolls the pod exactly when a rendered file changes.
func TestRenderedHash(t *testing.T) {
	a, err := Render(alphaParams())
	require.NoError(t, err)

	again, err := Render(alphaParams())
	require.NoError(t, err)
	require.Equal(t, a.Hash(), again.Hash(), "rendering must be deterministic")

	p := alphaParams()
	p.DERP.Hostname = "derp2.know-me.tools"
	b, err := Render(p)
	require.NoError(t, err)
	require.NotEqual(t, a.Hash(), b.Hash())

	p = alphaParams()
	p.LogLevel = "debug"
	c, err := Render(p)
	require.NoError(t, err)
	require.NotEqual(t, a.Hash(), c.Hash())
}
