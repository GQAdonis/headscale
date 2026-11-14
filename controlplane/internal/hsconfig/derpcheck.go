package hsconfig

import (
	"errors"
	"fmt"

	"go.yaml.in/yaml/v3"
)

// ErrDERPConfig is returned by CheckDERPConfig.
var ErrDERPConfig = errors.New("tenant DERP configuration")

// CheckDERPConfig is the SC-7 oracle for a rendered tenant ConfigMap (spec
// "Tenant DERP map / Rendered DERP map"): config.yaml disables the embedded
// DERP server, has a derp.urls key holding an empty list (a missing or null
// key is a failure, W-19: headscale's own default for urls is the public
// Tailscale DERP map) and loads exactly the derp.yaml path; derp.yaml
// has exactly one region with exactly one node whose hostname is wantHost.
// files is the ConfigMap's data. The e2e harness runs it through
// controlplane/hack/checkderpmap on `kubectl get configmap -o json` output.
func CheckDERPConfig(files map[string]string, wantHost string) error {
	var errs []error

	errs = append(errs, checkConfigDERP(files[ConfigFileName])...)
	errs = append(errs, checkDERPMap(files[DERPMapFileName], wantHost)...)

	if len(errs) > 0 {
		return fmt.Errorf("%w: %w", ErrDERPConfig, errors.Join(errs...))
	}

	return nil
}

func checkConfigDERP(body string) []error {
	if body == "" {
		return []error{fmt.Errorf("%s missing", ConfigFileName)}
	}

	var cfg struct {
		DERP *struct {
			Server struct {
				Enabled *bool `yaml:"enabled"`
			} `yaml:"server"`
			// URLs is a pointer so a missing (or null) key is told
			// apart from an explicit empty list.
			URLs  *[]string `yaml:"urls"`
			Paths []string  `yaml:"paths"`
		} `yaml:"derp"`
	}

	if err := yaml.Unmarshal([]byte(body), &cfg); err != nil {
		return []error{fmt.Errorf("parse %s: %w", ConfigFileName, err)}
	}

	if cfg.DERP == nil {
		return []error{fmt.Errorf("%s has no derp section", ConfigFileName)}
	}

	var errs []error

	if cfg.DERP.Server.Enabled == nil || *cfg.DERP.Server.Enabled {
		errs = append(errs, errors.New("derp.server.enabled must be false"))
	}

	switch {
	case cfg.DERP.URLs == nil:
		errs = append(errs, errors.New("derp.urls is missing; it must be present as an empty list"))
	case len(*cfg.DERP.URLs) != 0:
		errs = append(errs, fmt.Errorf("derp.urls must be empty, has %d entries", len(*cfg.DERP.URLs)))
	}

	wantPath := ConfigDir + "/" + DERPMapFileName
	if len(cfg.DERP.Paths) != 1 || cfg.DERP.Paths[0] != wantPath {
		errs = append(errs, fmt.Errorf("derp.paths must be exactly [%s], is %v", wantPath, cfg.DERP.Paths))
	}

	return errs
}

func checkDERPMap(body, wantHost string) []error {
	if body == "" {
		return []error{fmt.Errorf("%s missing", DERPMapFileName)}
	}

	var m derpMapFile
	if err := yaml.Unmarshal([]byte(body), &m); err != nil {
		return []error{fmt.Errorf("parse %s: %w", DERPMapFileName, err)}
	}

	if len(m.Regions) != 1 {
		return []error{fmt.Errorf("DERP map must have exactly one region, has %d", len(m.Regions))}
	}

	var errs []error

	for id, region := range m.Regions {
		if region.RegionID != id {
			errs = append(errs, fmt.Errorf("region key %d has regionid %d", id, region.RegionID))
		}

		if len(region.Nodes) != 1 {
			errs = append(errs, fmt.Errorf("region %d must have exactly one node, has %d", id, len(region.Nodes)))

			continue
		}

		node := region.Nodes[0]
		if node.HostName != wantHost {
			errs = append(errs, fmt.Errorf("region %d node hostname is %q, want %q", id, node.HostName, wantHost))
		}

		if node.RegionID != id {
			errs = append(errs, fmt.Errorf("region %d node has regionid %d", id, node.RegionID))
		}

		if node.STUNOnly {
			errs = append(errs, fmt.Errorf("region %d node is STUN-only", id))
		}
	}

	return errs
}
