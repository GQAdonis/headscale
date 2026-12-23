// Package signin checks an OpenID Connect sign-in service before a tenant
// uses it.
//
// The address comes from a Tenant, so the check is a request the operator
// makes on someone else's behalf. It therefore speaks only https on port
// 443, connects only to public addresses (tested on the address actually
// dialled, so a name that resolves to an internal address is refused too),
// follows no redirect, uses no proxy, and bounds time and size.
//
// Error texts end up in a Tenant's status, so they are the same for the same
// problem and never carry what the service sent beyond short quotes: a text
// that changes on every try would trigger the next reconcile, and an endless
// one would make the API server refuse the status. Details go to the log.
package signin

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	logf "sigs.k8s.io/controller-runtime/pkg/log"
)

const (
	discoveryPath = "/.well-known/openid-configuration"
	httpsPort     = "443"
	pkceMethod    = "S256"

	checkTimeout     = 10 * time.Second
	dialTimeout      = 5 * time.Second
	maxResponseBytes = 256 << 10
	maxQuoted        = 200

	// resultTTL is how long a result is reused, so many tenants of one
	// service, or many reconciles of one tenant, ask it once. It is below
	// the operator's retry interval.
	resultTTL = 50 * time.Second
)

var (
	// ErrUnavailable means the service did not answer; trying again later
	// can help.
	ErrUnavailable = errors.New("sign-in service unavailable")
	// ErrUnusable means the address is not allowed or the service cannot be
	// used as it is configured.
	ErrUnusable = errors.New("sign-in service cannot be used")

	errNotPublic = errors.New("not a public address")
)

// reserved are the ranges a sign-in service is never reached at. IsPrivate
// and similar cover the rest; see publicAddr.
var reserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),    // carrier-grade NAT, tailnets.
	netip.MustParsePrefix("168.63.129.16/32"), // Azure platform address.
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/32"), // Teredo.
	netip.MustParsePrefix("2002::/16"), // 6to4, can embed an internal IPv4.
}

// publicIPv6 holds every public IPv6 address.
var publicIPv6 = netip.MustParsePrefix("2000::/3")

// publicAddr reports whether a is a public unicast address.
func publicAddr(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsGlobalUnicast() || a.IsPrivate() {
		return false
	}

	if a.Is6() && !publicIPv6.Contains(a) {
		return false
	}

	return !slices.ContainsFunc(reserved, func(p netip.Prefix) bool { return p.Contains(a) })
}

// refusePrivate runs after name resolution, on the address being dialled.
func refusePrivate(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || !publicAddr(ap.Addr()) {
		return errNotPublic
	}

	return nil
}

// Checker checks sign-in services.
type Checker struct {
	client *http.Client

	mu      sync.Mutex
	results map[string]result
	now     func() time.Time
}

type result struct {
	err error
	at  time.Time
}

// NewChecker returns a Checker with the limits described on the package.
func NewChecker() *Checker {
	dialer := &net.Dialer{Timeout: dialTimeout, Control: refusePrivate}

	return newChecker(&http.Transport{
		DialContext:         dialer.DialContext,
		TLSHandshakeTimeout: dialTimeout,
		DisableKeepAlives:   true,
	})
}

func newChecker(transport *http.Transport) *Checker {
	return &Checker{results: map[string]result{}, now: time.Now, client: &http.Client{
		Transport:     transport,
		Timeout:       checkTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// ValidateIssuer checks the form of a service address.
func ValidateIssuer(issuer string) error {
	if strings.Contains(issuer, "?") {
		return fmt.Errorf("%w: the address must not contain a query", ErrUnusable)
	}

	return validateURL("the address", issuer)
}

func validateURL(what, raw string) error {
	u, err := url.Parse(raw)

	switch {
	case err != nil:
		return fmt.Errorf("%w: %s %s is not a valid address", ErrUnusable, what, quoted(raw))
	case u.Scheme != "https" || u.Hostname() == "" || u.Opaque != "":
		return fmt.Errorf("%w: %s %s must start with https:// and name a host", ErrUnusable, what, quoted(raw))
	case u.User != nil || strings.Contains(raw, "#"):
		return fmt.Errorf("%w: %s must not contain a user name or a fragment", ErrUnusable, what)
	case u.Port() != "" && u.Port() != httpsPort:
		// Tenant pods may only reach port 443.
		return fmt.Errorf("%w: %s %s must use port 443", ErrUnusable, what, quoted(raw))
	}

	return nil
}

type discovery struct {
	Issuer                string   `json:"issuer"`
	AuthorizationEndpoint string   `json:"authorization_endpoint"`
	TokenEndpoint         string   `json:"token_endpoint"`
	JWKSURI               string   `json:"jwks_uri"`
	UserinfoEndpoint      string   `json:"userinfo_endpoint"`
	PKCEMethods           []string `json:"code_challenge_methods_supported"`
}

// Check fetches the service's OpenID Connect configuration and signing keys
// and reports whether headscale can use them. The error wraps
// ErrUnavailable or ErrUnusable. It cannot tell whether the client ID and
// secret are right: only a sign-in shows that. A result is reused for
// resultTTL.
func (c *Checker) Check(ctx context.Context, issuer string) error {
	if err := ValidateIssuer(issuer); err != nil {
		return err
	}

	c.mu.Lock()
	known, ok := c.results[issuer]
	c.mu.Unlock()

	if ok && c.now().Sub(known.at) < resultTTL {
		return known.err
	}

	err := c.check(ctx, issuer)

	// The caller giving up says nothing about the service.
	if ctx.Err() != nil {
		return err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.now()
	maps.DeleteFunc(c.results, func(_ string, r result) bool { return now.Sub(r.at) >= resultTTL })
	c.results[issuer] = result{err: err, at: now}

	return err
}

func (c *Checker) check(ctx context.Context, issuer string) error {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()

	var d discovery
	if err := c.getJSON(ctx, strings.TrimSuffix(issuer, "/")+discoveryPath, &d); err != nil {
		return err
	}

	// headscale compares the two exactly, a trailing slash included.
	if d.Issuer != issuer {
		return fmt.Errorf("%w: the service calls itself %s, not %s; use its own spelling", ErrUnusable, quoted(d.Issuer), quoted(issuer))
	}

	endpoints := []struct{ what, url string }{
		{"authorization_endpoint", d.AuthorizationEndpoint},
		{"token_endpoint", d.TokenEndpoint},
		{"jwks_uri", d.JWKSURI},
	}
	if d.UserinfoEndpoint != "" {
		endpoints = append(endpoints, struct{ what, url string }{"userinfo_endpoint", d.UserinfoEndpoint})
	}

	for _, e := range endpoints {
		if err := validateURL("its "+e.what, e.url); err != nil {
			return err
		}
	}

	// Absent means the service does not say; an unknown parameter is
	// ignored by the OAuth 2.0 rules.
	if len(d.PKCEMethods) > 0 && !slices.Contains(d.PKCEMethods, pkceMethod) {
		return fmt.Errorf("%w: it does not support PKCE with %s", ErrUnusable, pkceMethod)
	}

	var keys struct {
		Keys []json.RawMessage `json:"keys"`
	}
	if err := c.getJSON(ctx, d.JWKSURI, &keys); err != nil {
		return err
	}

	if len(keys.Keys) == 0 {
		return fmt.Errorf("%w: it publishes no signing keys", ErrUnusable)
	}

	return nil
}

func (c *Checker) getJSON(ctx context.Context, address string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return fmt.Errorf("%w: invalid address", ErrUnusable)
	}

	req.Header.Set("Accept", "application/json")

	resp, err := c.client.Do(req)

	switch {
	case errors.Is(err, errNotPublic):
		return fmt.Errorf("%w: %s is not at a public address", ErrUnusable, quoted(req.URL.Host))
	case err != nil:
		logf.FromContext(ctx).Info("sign-in service did not answer", "error", err.Error())

		var badCert *tls.CertificateVerificationError
		if errors.As(err, &badCert) {
			return fmt.Errorf("%w: the certificate of %s is not valid", ErrUnavailable, quoted(req.URL.Host))
		}

		return fmt.Errorf("%w: %s did not answer", ErrUnavailable, quoted(req.URL.Host))
	}
	defer func() { _ = resp.Body.Close() }()

	switch {
	case resp.StatusCode >= http.StatusInternalServerError || resp.StatusCode == http.StatusTooManyRequests:
		return fmt.Errorf("%w: %s answered %d", ErrUnavailable, quoted(req.URL.Host), resp.StatusCode)
	case resp.StatusCode != http.StatusOK:
		return fmt.Errorf("%w: %s answered %d (redirects are not followed)", ErrUnusable, quoted(address), resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		logf.FromContext(ctx).Info("reading the sign-in service's answer", "error", err.Error())

		return fmt.Errorf("%w: the answer of %s broke off", ErrUnavailable, quoted(req.URL.Host))
	}

	if len(body) > maxResponseBytes {
		return fmt.Errorf("%w: the answer of %s is too large", ErrUnusable, quoted(req.URL.Host))
	}

	// The decoder's error can quote the body, which is not ours to show.
	if json.Unmarshal(body, into) != nil {
		return fmt.Errorf("%w: %s did not answer with OpenID Connect data", ErrUnusable, quoted(address))
	}

	return nil
}

// quoted bounds and escapes text that came from elsewhere.
func quoted(s string) string {
	if len(s) > maxQuoted {
		s = s[:maxQuoted] + "..."
	}

	return fmt.Sprintf("%q", s)
}
