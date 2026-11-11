// Package naming derives every per-tenant identifier from the tenant name.
//
// The tenant name is the tenant's only identity. It is validated at admission
// by CEL rules in the Tenant CRD; Validate mirrors those rules so the operator
// can refuse to act on a name that slipped past admission (for example when
// the CRD was installed without its validation rules).
package naming

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// BaseDomain is the public base domain under which tenant hostnames live.
const BaseDomain = "know-me.tools"

// MaxNameLength is the longest accepted tenant name. "tenant-" + 40 = 47 and
// "hs_" + 40 = 43 characters, both inside the 63-character Kubernetes label
// and Postgres identifier limits, with room for suffixed child names.
const MaxNameLength = 40

const (
	namespacePrefix = "tenant-"
	databasePrefix  = "hs_"
	magicDNSLabel   = "ts"
)

// ReservedNames are hostnames under BaseDomain that no tenant may claim.
// Keep in sync with the CEL rule on the Tenant type (api/v1alpha1).
var ReservedNames = []string{"derp", "api", "ts", "www", "auth", "admin", "controlplane"}

var dnsLabel = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

// Validation errors returned by Validate.
var (
	ErrNameEmpty    = errors.New("tenant name is empty")
	ErrNameTooLong  = fmt.Errorf("tenant name exceeds %d characters", MaxNameLength)
	ErrNameFormat   = errors.New("tenant name is not a lowercase RFC 1123 DNS label")
	ErrNameReserved = errors.New("tenant name is reserved")
)

// Validate reports whether name is an acceptable tenant name.
func Validate(name string) error {
	switch {
	case name == "":
		return ErrNameEmpty
	case len(name) > MaxNameLength:
		return fmt.Errorf("%w: %q has %d", ErrNameTooLong, name, len(name))
	case !dnsLabel.MatchString(name):
		return fmt.Errorf("%w: %q", ErrNameFormat, name)
	case slices.Contains(ReservedNames, name):
		return fmt.Errorf("%w: %q", ErrNameReserved, name)
	}

	return nil
}

// Identifiers are the values derived from a tenant name.
type Identifiers struct {
	// Namespace is tenant-<name>.
	Namespace string
	// DatabaseName is hs_<name> with hyphens mapped to underscores. The
	// mapping cannot collide because underscores are not valid in names.
	DatabaseName string
	// Hostname is <name>.know-me.tools.
	Hostname string
	// MagicDNSBaseDomain is <name>.ts.know-me.tools.
	MagicDNSBaseDomain string
}

// Derive computes the identifiers for a tenant name under BaseDomain. It
// does not validate the name; call Validate first.
func Derive(name string) Identifiers {
	return DeriveFor(name, BaseDomain)
}

// DeriveFor computes the identifiers for a tenant name under baseDomain
// (the operator's --base-domain). The hostname is <name>.<baseDomain> and
// the MagicDNS domain <name>.ts.<baseDomain>; the reserved name "ts" keeps
// the two from ever coinciding. It does not validate its inputs; call
// Validate and ValidateBaseDomain first.
func DeriveFor(name, baseDomain string) Identifiers {
	return Identifiers{
		Namespace:          namespacePrefix + name,
		DatabaseName:       databasePrefix + strings.ReplaceAll(name, "-", "_"),
		Hostname:           name + "." + baseDomain,
		MagicDNSBaseDomain: name + "." + magicDNSLabel + "." + baseDomain,
	}
}

// ErrBaseDomain is returned by ValidateBaseDomain.
var ErrBaseDomain = errors.New("base domain is not a lowercase DNS name with at least two labels")

// maxBaseDomainLength leaves room for "<40-char tenant>.ts." under the
// 253-character DNS name limit.
const maxBaseDomainLength = 253 - MaxNameLength - len(".ts.")

// ValidateBaseDomain reports whether domain can serve as the base domain:
// a lowercase DNS name of at least two labels, short enough that every
// derived MagicDNS domain stays a valid DNS name.
func ValidateBaseDomain(domain string) error {
	if len(domain) == 0 || len(domain) > maxBaseDomainLength {
		return fmt.Errorf("%w: length %d", ErrBaseDomain, len(domain))
	}

	labels := strings.Split(domain, ".")
	if len(labels) < 2 { //nolint:mnd // a registrable domain has at least two labels.
		return fmt.Errorf("%w: %q", ErrBaseDomain, domain)
	}

	for _, l := range labels {
		if len(l) > 63 || !dnsLabel.MatchString(l) { //nolint:mnd // RFC 1035 label limit.
			return fmt.Errorf("%w: %q", ErrBaseDomain, domain)
		}
	}

	return nil
}
