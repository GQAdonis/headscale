package hsconfig

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The SC-7 oracle accepts exactly what Render produces and rejects each
// way a tenant could reach another relay.
func TestCheckDERPConfig(t *testing.T) {
	r, err := Render(alphaParams())
	require.NoError(t, err)

	good := r.Files()
	require.NoError(t, CheckDERPConfig(good, "derp.know-me.tools"))

	twoRegions := good[DERPMapFileName] + `  901:
    regionid: 901
    regioncode: other
    regionname: other
    nodes:
      - name: 901a
        regionid: 901
        hostname: derp.example.org
        stunport: 3478
        stunonly: false
        derpport: 443
`

	tests := []struct {
		name   string
		mutate func(files map[string]string)
		host   string
	}{
		{name: "wrong host", host: "derp.example.org"},
		{name: "public DERP map", mutate: func(f map[string]string) {
			f[ConfigFileName] = strings.Replace(f[ConfigFileName], "urls: []", "urls:\n    - https://controlplane.tailscale.com/derpmap/default", 1)
		}},
		{name: "embedded DERP server", mutate: func(f map[string]string) {
			f[ConfigFileName] = strings.Replace(f[ConfigFileName], "server:\n    enabled: false", "server:\n    enabled: true", 1)
		}},
		{name: "second region", mutate: func(f map[string]string) { f[DERPMapFileName] = twoRegions }},
		{name: "missing DERP map", mutate: func(f map[string]string) { delete(f, DERPMapFileName) }},
		{name: "missing config", mutate: func(f map[string]string) { delete(f, ConfigFileName) }},
		// W-19: a missing urls key means headscale's default (the public
		// Tailscale DERP map), not an empty list.
		{name: "missing derp.urls key", mutate: func(f map[string]string) {
			f[ConfigFileName] = strings.Replace(f[ConfigFileName], "\n  urls: []", "", 1)
		}},
		{name: "null derp.urls", mutate: func(f map[string]string) {
			f[ConfigFileName] = strings.Replace(f[ConfigFileName], "urls: []", "urls: null", 1)
		}},
		{name: "extra derp path", mutate: func(f map[string]string) {
			f[ConfigFileName] = strings.Replace(f[ConfigFileName], "- /etc/headscale/derp.yaml", "- /etc/headscale/derp.yaml\n    - /tmp/other.yaml", 1)
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			files := map[string]string{}
			for k, v := range good {
				files[k] = v
			}

			if tt.mutate != nil {
				tt.mutate(files)
				require.NotEqual(t, good, files, "the mutation must apply")
			}

			host := tt.host
			if host == "" {
				host = "derp.know-me.tools"
			}

			require.ErrorIs(t, CheckDERPConfig(files, host), ErrDERPConfig)
		})
	}
}
