package signin

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const testIssuer = "https://example.com"

const (
	goodDiscovery = `{"issuer":"https://example.com","authorization_endpoint":"https://example.com/auth",
"token_endpoint":"https://example.com/token","jwks_uri":"https://example.com/keys","code_challenge_methods_supported":["plain","S256"]}`
	goodKeys = `{"keys":[{"kty":"RSA"}]}`
)

// serve runs a TLS service that every host name reaches; httptest's
// certificate is valid for example.com.
func serve(t *testing.T, h http.HandlerFunc) *Checker {
	t.Helper()

	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)

	tr := srv.Client().Transport.(*http.Transport).Clone()
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}

	return newChecker(tr)
}

func answers(discovery, keys string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case discoveryPath:
			_, _ = w.Write([]byte(discovery))
		case "/keys":
			_, _ = w.Write([]byte(keys))
		default:
			http.NotFound(w, r)
		}
	}
}

func TestCheckAcceptsWorkingService(t *testing.T) {
	require.NoError(t, serve(t, answers(goodDiscovery, goodKeys)).Check(context.Background(), testIssuer))
}

func TestCheckRefusesUnusableService(t *testing.T) {
	redirect := func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://10.0.0.1/", http.StatusFound)
	}

	tests := []struct {
		name    string
		handler http.HandlerFunc
		want    string
	}{
		{"other issuer", answers(strings.Replace(goodDiscovery, testIssuer, testIssuer+"/", 1), goodKeys), "calls itself"},
		{"plain http token endpoint", answers(strings.Replace(goodDiscovery, "https://example.com/token", "http://example.com/token", 1), goodKeys), "token_endpoint"},
		{"token endpoint on another port", answers(strings.Replace(goodDiscovery, "example.com/token", "example.com:8443/token", 1), goodKeys), "port 443"},
		{"no PKCE S256", answers(strings.Replace(goodDiscovery, `"plain","S256"`, `"plain"`, 1), goodKeys), "PKCE"},
		{"no keys", answers(goodDiscovery, `{"keys":[]}`), "no signing keys"},
		{"not JSON", answers("<html>hello-body</html>", goodKeys), "OpenID Connect data"},
		{"too large", answers(strings.Repeat(" ", maxResponseBytes+1), goodKeys), "too large"},
		{"redirect", redirect, "redirects are not followed"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := serve(t, tt.handler).Check(context.Background(), testIssuer)
			require.ErrorIs(t, err, ErrUnusable)
			require.ErrorContains(t, err, tt.want)
			require.NotContains(t, err.Error(), "hello-body")
		})
	}
}

func TestCheckReportsOutage(t *testing.T) {
	down := serve(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	require.ErrorIs(t, down.Check(context.Background(), testIssuer), ErrUnavailable)
}

// Status messages must not change from one try to the next.
func TestCheckMessagesAreStable(t *testing.T) {
	reset := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		conn, _, err := http.NewResponseController(w).Hijack()
		if err == nil {
			_ = conn.Close()
		}
	})

	first := reset.check(context.Background(), testIssuer)
	require.ErrorIs(t, first, ErrUnavailable)
	require.EqualError(t, first, reset.check(context.Background(), testIssuer).Error())

	// A long address the service sends stays out of the message.
	long := strings.Replace(goodDiscovery, "example.com/keys", "example.com/"+strings.Repeat("k", 50_000), 1)
	err := serve(t, answers(long, goodKeys)).Check(context.Background(), testIssuer)
	require.Error(t, err)
	require.Less(t, len(err.Error()), 1000)
}

func TestCheckReusesResultBriefly(t *testing.T) {
	calls := 0
	c := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		calls++

		w.WriteHeader(http.StatusBadGateway)
	})
	now := time.Now()
	c.now = func() time.Time { return now }

	for range 3 {
		require.ErrorIs(t, c.Check(context.Background(), testIssuer), ErrUnavailable)
	}

	require.Equal(t, 1, calls)

	now = now.Add(resultTTL)
	require.Error(t, c.Check(context.Background(), testIssuer))
	require.Equal(t, 2, calls)
}

func TestCheckAcceptsEndpointWithQuery(t *testing.T) {
	d := strings.Replace(goodDiscovery, "example.com/token", "example.com/token?p=policy", 1)
	require.NoError(t, serve(t, answers(d, goodKeys)).Check(context.Background(), testIssuer))
}

// The guard runs on the dialled address, so a literal address and a name
// resolving to one are both refused.
func TestCheckRefusesInternalAddresses(t *testing.T) {
	for _, issuer := range []string{"https://127.0.0.1", "https://localhost", "https://[::1]", "https://10.0.0.1", "https://169.254.169.254"} {
		err := NewChecker().Check(context.Background(), issuer)
		require.ErrorIs(t, err, ErrUnusable, issuer)
		require.ErrorContains(t, err, "public address", issuer)
	}
}

func TestPublicAddr(t *testing.T) {
	for _, a := range []string{
		"0.0.0.0", "10.1.2.3", "100.64.0.1", "127.0.0.1", "168.63.129.16", "169.254.169.254", "172.16.0.1", "192.168.1.1", "224.0.0.1", "255.255.255.255",
		"::", "::1", "::ffff:10.0.0.1", "fd00::1", "fe80::1", "ff02::1", "64:ff9b::a00:1", "2002:a00:1::", "fec0::1", "::10.0.0.1",
	} {
		require.False(t, publicAddr(netip.MustParseAddr(a)), a)
	}

	for _, a := range []string{"1.1.1.1", "172.32.0.1", "2606:4700:4700::1111"} {
		require.True(t, publicAddr(netip.MustParseAddr(a)), a)
	}
}

func TestValidateIssuer(t *testing.T) {
	for _, ok := range []string{"https://oauth.know-me.tools", "https://slug.projects.oryapis.com", "https://example.com:443/realm/"} {
		require.NoError(t, ValidateIssuer(ok), ok)
	}

	for _, bad := range []string{"", "http://example.com", "https://", "https://u:p@example.com", "https://example.com?a=b", "https://example.com#x", "https://example.com:8443", "example.com"} {
		require.ErrorIs(t, ValidateIssuer(bad), ErrUnusable, bad)
	}
}
