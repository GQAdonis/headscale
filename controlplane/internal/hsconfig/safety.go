package hsconfig

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strings"
)

// Errors returned by the safety checks. They mirror headscale's own config
// validation (hscontrol/types/config.go), which the control plane must not
// import (constraint controlplane-isolated-from-core).
var (
	// ErrServerURLSame mirrors headscale's errServerURLSame: server_url's
	// host equals dns.base_domain.
	ErrServerURLSame = errors.New("server_url host equals dns.base_domain")
	// ErrServerURLSuffix mirrors headscale's errServerURLSuffix: server_url's
	// host is a subdomain of dns.base_domain, which MagicDNS would capture.
	ErrServerURLSuffix = errors.New("server_url host is a subdomain of dns.base_domain")
	// ErrServerURLInvalid means server_url is not an absolute https URL.
	ErrServerURLInvalid = errors.New("server_url is not an absolute https URL with a host")
	// ErrPrefixOutOfRange means a tenant prefix is not inside the Tailscale
	// range for its family (100.64.0.0/10 or fd7a:115c:a1e0::/48).
	ErrPrefixOutOfRange = errors.New("prefix is outside the Tailscale range")
	// ErrPrefixInvalid means a prefix is missing, unmasked or of the wrong
	// family.
	ErrPrefixInvalid = errors.New("prefix is invalid")
)

// The ranges headscale treats as standard (tsaddr.CGNATRange and
// tsaddr.TailscaleULARange). headscale only warns about prefixes outside
// them; the control plane refuses them, because tenant prefixes come from
// its own allocator and anything else is a bug.
var (
	cgnatRange      = netip.MustParsePrefix("100.64.0.0/10")
	tailscaleULA    = netip.MustParsePrefix("fd7a:115c:a1e0::/48")
	errNotMasked    = errors.New("prefix has host bits set")
	errWrongFamily  = errors.New("prefix has the wrong address family")
	errInvalidValue = errors.New("prefix is not valid")
)

// CheckServerURL mirrors headscale's isSafeServerURL: the server_url host
// must be neither equal to baseDomain nor a subdomain of it, otherwise
// MagicDNS would resolve the control server's own name inside the tailnet
// and clients could lose the control plane and DERP. It also requires an
// absolute https URL, which headscale does not but every tenant URL is.
func CheckServerURL(serverURL, baseDomain string) error {
	u, err := url.Parse(serverURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return fmt.Errorf("%w: %q", ErrServerURLInvalid, serverURL)
	}

	host := u.Hostname()

	if host == baseDomain {
		return fmt.Errorf("%w: %q", ErrServerURLSame, host)
	}

	if strings.HasSuffix(host, "."+baseDomain) {
		return fmt.Errorf("%w: %q under %q", ErrServerURLSuffix, host, baseDomain)
	}

	return nil
}

// CheckPrefixes requires v4 to be a masked IPv4 prefix inside 100.64.0.0/10
// and v6 a masked IPv6 prefix inside fd7a:115c:a1e0::/48.
func CheckPrefixes(v4, v6 netip.Prefix) error {
	if err := checkPrefix(v4, cgnatRange, true); err != nil {
		return fmt.Errorf("prefixes.v4: %w", err)
	}

	if err := checkPrefix(v6, tailscaleULA, false); err != nil {
		return fmt.Errorf("prefixes.v6: %w", err)
	}

	return nil
}

func checkPrefix(p, within netip.Prefix, wantV4 bool) error {
	switch {
	case !p.IsValid():
		return fmt.Errorf("%w: %w", ErrPrefixInvalid, errInvalidValue)
	case p.Addr().Is4() != wantV4:
		return fmt.Errorf("%w: %w: %s", ErrPrefixInvalid, errWrongFamily, p)
	case p.Masked() != p:
		return fmt.Errorf("%w: %w: %s", ErrPrefixInvalid, errNotMasked, p)
	case p.Bits() < within.Bits() || !within.Contains(p.Addr()):
		return fmt.Errorf("%w: %s not inside %s", ErrPrefixOutOfRange, p, within)
	}

	return nil
}
