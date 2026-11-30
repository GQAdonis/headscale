package hsconfig

import (
	"fmt"
	"regexp"
)

// Tenant DERP map (shared-derp-verify-fanout task 5.3, spec "Tenant DERP
// map").
//
// headscale refuses to start when no DERP region remains after loading
// derp.urls and derp.paths. Every tenant config disables the embedded DERP
// server, leaves derp.urls empty (no public Tailscale map) and lists one
// derp.paths file, derp.yaml in the tenant ConfigMap, holding exactly one
// region: the shared derper deploy/components/derper runs at
// derp.<base domain>, HTTPS on 443 and STUN on 3478 (its LoadBalancer
// ports). The node carries no IPv4/IPv6 address, so clients resolve the
// hostname through DNS: production points derp.<base domain> at the derper
// LoadBalancer, and the e2e harness maps it to the derper Service in
// CoreDNS, never to the tenant Gateway.

// Defaults for the shared region.
const (
	DefaultDERPRegionID   = 900
	DefaultDERPRegionCode = "know-me"
	DefaultDERPRegionName = "know-me shared DERP"
	// DefaultDERPSTUNPort is the derper's STUN port (UDP), as exposed by
	// its LoadBalancer.
	DefaultDERPSTUNPort = 3478
	// DefaultDERPPort is the derper's HTTPS port, as exposed by its
	// LoadBalancer.
	DefaultDERPPort   = 443
	derpHostnameLabel = "derp"
	minDERPRegionID   = 900 // IDs below 900 are Tailscale's public regions.
	maxDERPRegionID   = 999
	maxPort           = 65535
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
	// STUNPort is the derper's public STUN (UDP) port, 1-65535. It is
	// written explicitly: tailcfg reads 0 as 3478 and -1 as "no STUN".
	STUNPort int
	// DERPPort is the derper's public HTTPS port, 1-65535 (tailcfg reads 0
	// as 443).
	DERPPort int
}

// DefaultDERPRegion is the shared region for baseDomain.
func DefaultDERPRegion(baseDomain string) DERPRegion {
	return DERPRegion{
		RegionID:   DefaultDERPRegionID,
		RegionCode: DefaultDERPRegionCode,
		RegionName: DefaultDERPRegionName,
		Hostname:   derpHostnameLabel + "." + baseDomain,
		STUNPort:   DefaultDERPSTUNPort,
		DERPPort:   DefaultDERPPort,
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

// RenderDERPMap validates r and renders the derp.paths file: exactly one
// region with exactly one node. The region's regionid matches its key and
// its node's regionid, as headscale 0.30 requires of every loaded map. The
// node has no ipv4/ipv6 keys, so clients resolve Hostname through DNS.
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
	case r.STUNPort < 1 || r.STUNPort > maxPort || r.DERPPort < 1 || r.DERPPort > maxPort:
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
