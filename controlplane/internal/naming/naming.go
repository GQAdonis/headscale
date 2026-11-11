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

// Derive computes the identifiers for a tenant name. It does not validate the
// name; call Validate first.
func Derive(name string) Identifiers {
	return Identifiers{
		Namespace:          namespacePrefix + name,
		DatabaseName:       databasePrefix + strings.ReplaceAll(name, "-", "_"),
		Hostname:           name + "." + BaseDomain,
		MagicDNSBaseDomain: name + "." + magicDNSLabel + "." + BaseDomain,
	}
}
