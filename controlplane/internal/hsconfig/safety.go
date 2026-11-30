package hsconfig

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"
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
	// ErrBaseDomainInvalid means dns.base_domain is empty or not in
	// canonical form: a lowercase DNS-1123 subdomain without a trailing
	// dot (W-20). It is refused, not rewritten, so the comparison with
	// server_url and the rendered value are the same string.
	ErrBaseDomainInvalid = errors.New("dns.base_domain is not a canonical domain name")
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
//
// baseDomain must be canonical (CheckBaseDomain); the server_url host is
// compared case-insensitively and without a trailing dot, as DNS does, so
// "Alpha.Know-Me.Tools." cannot slip past a lowercase base domain.
func CheckServerURL(serverURL, baseDomain string) error {
	if err := CheckBaseDomain(baseDomain); err != nil {
		return err
	}

	u, err := url.Parse(serverURL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return fmt.Errorf("%w: %q", ErrServerURLInvalid, serverURL)
	}

	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" {
		return fmt.Errorf("%w: %q", ErrServerURLInvalid, serverURL)
	}

	if host == baseDomain {
		return fmt.Errorf("%w: %q", ErrServerURLSame, host)
	}

	if strings.HasSuffix(host, "."+baseDomain) {
		return fmt.Errorf("%w: %q under %q", ErrServerURLSuffix, host, baseDomain)
	}

	return nil
}

// CheckBaseDomain requires a non-empty, lowercase DNS-1123 subdomain with
// no trailing dot (W-20).
func CheckBaseDomain(baseDomain string) error {
	switch {
	case baseDomain == "":
		return fmt.Errorf("%w: empty", ErrBaseDomainInvalid)
	case strings.HasSuffix(baseDomain, "."):
		return fmt.Errorf("%w: %q has a trailing dot", ErrBaseDomainInvalid, baseDomain)
	case strings.ToLower(baseDomain) != baseDomain:
		return fmt.Errorf("%w: %q is not lowercase", ErrBaseDomainInvalid, baseDomain)
	}

	if msgs := validation.IsDNS1123Subdomain(baseDomain); len(msgs) > 0 {
		return fmt.Errorf("%w: %q: %s", ErrBaseDomainInvalid, baseDomain, strings.Join(msgs, "; "))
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
