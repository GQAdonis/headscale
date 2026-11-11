package hsconfig

import (
	"fmt"
	"regexp"
)

// DERP hook for shared-derp-verify-fanout (change 5).
//
// headscale refuses to start when no DERP region remains after loading
// derp.urls and derp.paths, and this release disables both the embedded
// DERP server and the public Tailscale map. Every tenant config therefore
// lists one derp.paths file, derp.yaml in the tenant ConfigMap, holding the
// single shared region described by DERPRegion. The region points at the
// shared derper (derp.<base domain>) that change 5 deploys; until it exists
// headscale still starts, and clients simply cannot relay.
//
// Change 5 owns the content: it may change DefaultDERPRegion, the operator
// flags that fill DERPRegion, or RenderDERPMap, but the seam (one file at
// ConfigDir/DERPMapFileName referenced from derp.paths, derp.urls empty) is
// what the renderer guarantees.

// Defaults for the shared region.
const (
	DefaultDERPRegionID   = 900
	DefaultDERPRegionCode = "know-me"
	DefaultDERPRegionName = "know-me shared DERP"
	derpHostnameLabel     = "derp"
	minDERPRegionID       = 900 // IDs below 900 are Tailscale's public regions.
	maxDERPRegionID       = 999
	maxPort               = 65535
)

// DERPRegion is the shared DERP region written to derp.yaml.
type DERPRegion struct {
	// RegionID is the DERP region ID, 900–999.
	RegionID int
	// RegionCode is a short lowercase code shown by `tailscale netcheck`.
	RegionCode string
	// RegionName is a human-readable name.
	RegionName string
	// Hostname is the derper's public DNS name, derp.<base domain>.
	Hostname string
	// STUNPort is the derper's STUN port; 0 means 3478.
	STUNPort int
	// DERPPort is the derper's HTTPS port; 0 means 443.
	DERPPort int
}

// DefaultDERPRegion is the shared region for baseDomain.
func DefaultDERPRegion(baseDomain string) DERPRegion {
	return DERPRegion{
		RegionID:   DefaultDERPRegionID,
		RegionCode: DefaultDERPRegionCode,
		RegionName: DefaultDERPRegionName,
		Hostname:   derpHostnameLabel + "." + baseDomain,
	}
}

var (
	regionCodePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	regionNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]{0,63}$`)
	hostnamePattern   = regexp.MustCompile(`^([a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?\.)+[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)
)

// derpMapFile is headscale's derp.paths YAML shape (see derp-example.yaml):
// lowercase tailcfg.DERPMap field names and integer region keys.
type derpMapFile struct {
	Regions map[int]derpRegionFile `yaml:"regions"`
}

type derpRegionFile struct {
	RegionID   int            `yaml:"regionid"`
	RegionCode string         `yaml:"regioncode"`
	RegionName string         `yaml:"regionname"`
	Nodes      []derpNodeFile `yaml:"nodes"`
}

type derpNodeFile struct {
	Name     string `yaml:"name"`
	RegionID int    `yaml:"regionid"`
	HostName string `yaml:"hostname"`
	STUNPort int    `yaml:"stunport"`
	STUNOnly bool   `yaml:"stunonly"`
	DERPPort int    `yaml:"derpport"`
}

// RenderDERPMap validates r and renders the derp.paths file. The region's
// regionid matches its key and its one node's regionid, as headscale 0.30
// requires of every loaded map.
func RenderDERPMap(r DERPRegion) ([]byte, error) {
	switch {
	case r.RegionID < minDERPRegionID || r.RegionID > maxDERPRegionID:
		return nil, fmt.Errorf("%w: DERP region ID %d outside %d-%d", ErrInvalidParams, r.RegionID, minDERPRegionID, maxDERPRegionID)
	case !regionCodePattern.MatchString(r.RegionCode):
		return nil, fmt.Errorf("%w: DERP region code %q", ErrInvalidParams, r.RegionCode)
	case !regionNamePattern.MatchString(r.RegionName):
		return nil, fmt.Errorf("%w: DERP region name %q", ErrInvalidParams, r.RegionName)
	case len(r.Hostname) > 253 || !hostnamePattern.MatchString(r.Hostname): //nolint:mnd // DNS name limit.
		return nil, fmt.Errorf("%w: DERP hostname %q", ErrInvalidParams, r.Hostname)
	case r.STUNPort < 0 || r.STUNPort > maxPort || r.DERPPort < 0 || r.DERPPort > maxPort:
		return nil, fmt.Errorf("%w: DERP ports %d/%d", ErrInvalidParams, r.STUNPort, r.DERPPort)
	}

	file := derpMapFile{Regions: map[int]derpRegionFile{
		r.RegionID: {
			RegionID:   r.RegionID,
			RegionCode: r.RegionCode,
			RegionName: r.RegionName,
			Nodes: []derpNodeFile{{
				Name:     fmt.Sprintf("%da", r.RegionID),
				RegionID: r.RegionID,
				HostName: r.Hostname,
				STUNPort: r.STUNPort,
				DERPPort: r.DERPPort,
			}},
		},
	}}

	body, err := marshal(file)
	if err != nil {
		return nil, fmt.Errorf("marshal DERP map: %w", err)
	}

	header := "# Shared DERP region for every tenant (decision 7a), rendered by the headscale control plane.\n"

	return append([]byte(header), body...), nil
}
