// Package headscaleapi is the control plane's narrow client for one tenant
// instance's /api/v1, built on the generated client in gen/client/v1 (the
// only core package the control plane may import).
//
// The admin API key is sent as a Bearer header and never appears in errors.
// Response bodies are not copied into errors either: errors carry the
// operation and HTTP status only.
//
// A tenant instance is not trusted to behave (security review 6.4, N1):
// every response body is capped at MaxResponseBytes and redirects are never
// followed, whatever HTTP client the caller supplies, so one compromised
// instance cannot exhaust the shared operator's memory or point its calls
// elsewhere.
package headscaleapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	clientv1 "github.com/juanfont/headscale/gen/client/v1"
)

// DefaultTimeout bounds every request when New is given no HTTP client.
const DefaultTimeout = 10 * time.Second

// MaxResponseBytes caps every tenant response body (8 MiB). The largest
// legitimate answer the operator reads is the user listing, which carries
// names and picture addresses people chose at their sign-in service. It is
// generous because access rules cannot be updated while it is exceeded.
const MaxResponseBytes = 8 << 20

// healthPath is headscale's unauthenticated health endpoint. It answers 200
// only when the instance can reach its database
// (hscontrol/handlers.go, HealthHandler).
const healthPath = "/health"

var (
	// ErrUnauthorized means the instance rejected the API key (HTTP 401).
	ErrUnauthorized = errors.New("headscale api: api key rejected (401)")
	// ErrUnexpectedStatus wraps any other non-200 answer.
	ErrUnexpectedStatus = errors.New("headscale api: unexpected status")
	// ErrMalformedResponse means a 200 answer without the expected body.
	ErrMalformedResponse = errors.New("headscale api: malformed response")
	// ErrResponseTooLarge means a response body exceeded MaxResponseBytes.
	ErrResponseTooLarge = errors.New("headscale api: response body exceeds limit")
	// ErrNotReady means the unauthenticated /health answered non-200: the
	// instance is up but cannot reach its database.
	ErrNotReady = errors.New("headscale api: instance not ready")
	// ErrNotFound means the instance does not know the object (HTTP 404).
	// It is returned together with ErrUnexpectedStatus.
	ErrNotFound = errors.New("headscale api: not found (404)")
)

// Client talks to one tenant instance with its admin API key.
type Client struct {
	api     *clientv1.ClientWithResponses
	http    *http.Client
	baseURL string
}

// NewHTTPClient returns the client for tenant calls: DefaultTimeout, no
// proxy, bodies capped at MaxResponseBytes, redirects not followed.
func NewHTTPClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone() //nolint:forcetypeassert // the stdlib default is a *http.Transport.
	transport.Proxy = nil

	return bounded(&http.Client{Timeout: DefaultTimeout, Transport: transport})
}

// bounded returns a copy of c whose responses are capped and whose
// redirects are returned rather than followed.
func bounded(c *http.Client) *http.Client {
	out := *c

	base := out.Transport
	if base == nil {
		base = http.DefaultTransport
	}

	if _, already := base.(limitBodyTransport); !already {
		out.Transport = limitBodyTransport{base: base, max: MaxResponseBytes}
	}

	out.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	return &out
}

// limitBodyTransport caps response bodies: reading past max fails with
// ErrResponseTooLarge, so io.ReadAll in the generated client stops there.
type limitBodyTransport struct {
	base http.RoundTripper
	max  int64
}

func (t limitBodyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}

	resp.Body = &limitedBody{rc: resp.Body, remaining: t.max}

	return resp, nil
}

type limitedBody struct {
	rc        io.ReadCloser
	remaining int64
}

func (b *limitedBody) Read(p []byte) (int, error) {
	if b.remaining < 0 {
		return 0, ErrResponseTooLarge
	}

	// Allow one byte past the limit so an exactly-full body still reaches
	// EOF, while a longer one is detected.
	if int64(len(p)) > b.remaining+1 {
		p = p[:b.remaining+1]
	}

	n, err := b.rc.Read(p)
	b.remaining -= int64(n)

	if b.remaining < 0 {
		return n, ErrResponseTooLarge
	}

	return n, err //nolint:wrapcheck // io.EOF must reach the reader unwrapped.
}

func (b *limitedBody) Close() error { return b.rc.Close() }

// New returns a client for baseURL (for example
// http://headscale.tenant-alpha.svc:8080). A nil httpClient means
// NewHTTPClient(); any client given is wrapped with the body cap and the
// no-redirect rule.
func New(baseURL, apiKey string, httpClient *http.Client) (*Client, error) {
	if httpClient == nil {
		httpClient = NewHTTPClient()
	} else {
		httpClient = bounded(httpClient)
	}

	bearer := "Bearer " + apiKey

	api, err := clientv1.NewClientWithResponses(baseURL,
		clientv1.WithHTTPClient(httpClient),
		clientv1.WithRequestEditorFn(func(_ context.Context, req *http.Request) error {
			req.Header.Set("Authorization", bearer)

			return nil
		}),
	)
	if err != nil {
		return nil, fmt.Errorf("headscale api: build client: %w", err)
	}

	return &Client{api: api, http: httpClient, baseURL: strings.TrimSuffix(baseURL, "/")}, nil
}

func statusError(op string, code int) error {
	switch code {
	case http.StatusUnauthorized:
		return fmt.Errorf("%s: %w", op, ErrUnauthorized)
	case http.StatusNotFound:
		return fmt.Errorf("%s: %w %d: %w", op, ErrUnexpectedStatus, code, ErrNotFound)
	}

	return fmt.Errorf("%s: %w %d", op, ErrUnexpectedStatus, code)
}

// transportError wraps a transport failure. net/http errors name the
// method and URL but never headers, so the Bearer key cannot appear.
func transportError(op string, err error) error {
	return fmt.Errorf("%s: %w", op, err)
}

// Health calls GET /api/v1/health, the cheap authenticated call used to
// verify the admin key. It returns ErrUnauthorized on 401.
func (c *Client) Health(ctx context.Context) error {
	const op = "health"

	resp, err := c.api.HealthWithResponse(ctx)
	if err != nil {
		return transportError(op, err)
	}

	if resp.StatusCode() != http.StatusOK {
		return statusError(op, resp.StatusCode())
	}

	return nil
}

// Ready calls the unauthenticated GET /health. headscale answers 200 only
// when its database is reachable, and answers 401 to every authenticated
// call while it is not (hscontrol/api/v1/api.go), so the operator checks
// Ready before treating a 401 as a rejected key (security review 6.4, M3).
func (c *Client) Ready(ctx context.Context) error {
	const op = "ready"

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+healthPath, nil)
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return transportError(op, err)
	}
	defer func() { _ = resp.Body.Close() }()

	_, _ = io.Copy(io.Discard, resp.Body) // bounded by limitBodyTransport

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %w (status %d)", op, ErrNotReady, resp.StatusCode)
	}

	return nil
}

// ExpireAPIKey expires the admin API key whose prefix (the identifier of
// hskey-api-<identifier>-<secret>, or a legacy 7-character prefix) is given.
// A key the instance no longer knows returns ErrNotFound.
func (c *Client) ExpireAPIKey(ctx context.Context, prefix string) error {
	const op = "expire api key"

	resp, err := c.api.ExpireApiKeyWithResponse(ctx, clientv1.ExpireApiKeyJSONRequestBody{Prefix: &prefix})
	if err != nil {
		return transportError(op, err)
	}

	if resp.StatusCode() != http.StatusOK {
		return statusError(op, resp.StatusCode())
	}

	return nil
}

// User is a headscale user.
type User struct {
	ID   string
	Name string
	// Email and ProviderID are set for people who signed in with an account.
	Email      string
	ProviderID string
}

func userFromAPI(u clientv1.User) User {
	return User{ID: u.Id, Name: u.Name, Email: u.Email, ProviderID: u.ProviderId}
}

// ListUsers returns every user of the instance.
func (c *Client) ListUsers(ctx context.Context) ([]User, error) {
	return c.listUsers(ctx, &clientv1.ListUsersParams{})
}

func (c *Client) listUsers(ctx context.Context, params *clientv1.ListUsersParams) ([]User, error) {
	const op = "list users"

	list, err := c.api.ListUsersWithResponse(ctx, params)
	if err != nil {
		return nil, transportError(op, err)
	}

	if list.StatusCode() != http.StatusOK {
		return nil, statusError(op, list.StatusCode())
	}

	if list.JSON200 == nil {
		return nil, fmt.Errorf("%s: %w", op, ErrMalformedResponse)
	}

	users := make([]User, 0, len(list.JSON200.Users))
	for _, u := range list.JSON200.Users {
		users = append(users, userFromAPI(u))
	}

	return users, nil
}

// Policy returns the policy in force. An instance that has none answers with
// an error status, which is returned as ErrUnexpectedStatus.
func (c *Client) Policy(ctx context.Context) (string, error) {
	const op = "get policy"

	resp, err := c.api.GetPolicyWithResponse(ctx)
	if err != nil {
		return "", transportError(op, err)
	}

	if resp.StatusCode() != http.StatusOK {
		return "", statusError(op, resp.StatusCode())
	}

	if resp.JSON200 == nil {
		return "", fmt.Errorf("%s: %w", op, ErrMalformedResponse)
	}

	return resp.JSON200.Policy, nil
}

// SetPolicy stores and applies a policy. The instance needs policy.mode
// database, and keeps its previous policy if it refuses this one.
func (c *Client) SetPolicy(ctx context.Context, policy string) error {
	const op = "set policy"

	resp, err := c.api.SetPolicyWithResponse(ctx, clientv1.SetPolicyJSONRequestBody{Policy: &policy})
	if err != nil {
		return transportError(op, err)
	}

	if resp.StatusCode() != http.StatusOK {
		return statusError(op, resp.StatusCode())
	}

	return nil
}

// EnsureUser returns the user called name, creating it if absent. created
// reports whether this call created it. Listing first keeps restarts from
// creating duplicates.
func (c *Client) EnsureUser(ctx context.Context, name string) (User, bool, error) {
	users, err := c.listUsers(ctx, &clientv1.ListUsersParams{Name: &name})
	if err != nil {
		return User{}, false, err
	}

	// A person who signed in under the tenant's name is not its user.
	for _, u := range users {
		if u.Name == name && u.ProviderID == "" {
			return u, false, nil
		}
	}

	created, err := c.api.CreateUserWithResponse(ctx, clientv1.CreateUserJSONRequestBody{Name: &name})
	if err != nil {
		return User{}, false, transportError("create user", err)
	}

	if created.StatusCode() != http.StatusOK {
		return User{}, false, statusError("create user", created.StatusCode())
	}

	if created.JSON200 == nil || created.JSON200.User.Id == "" {
		return User{}, false, fmt.Errorf("create user: %w", ErrMalformedResponse)
	}

	return userFromAPI(created.JSON200.User), true, nil
}

// PreAuthKey is the part of a pre-auth key the control plane uses. Key is
// set only on creation; listings mask it.
type PreAuthKey struct {
	ID         string
	Key        string
	Used       bool
	Reusable   bool
	Ephemeral  bool
	Expiration *time.Time
}

// Expired reports whether the key's expiration is at or before now.
func (k PreAuthKey) Expired(now time.Time) bool {
	return k.Expiration != nil && !k.Expiration.After(now)
}

// CreatePreAuthKey creates a single-use (not reusable), non-ephemeral key
// for userID that expires at expiration.
func (c *Client) CreatePreAuthKey(ctx context.Context, userID string, expiration time.Time) (PreAuthKey, error) {
	const op = "create pre-auth key"

	notReusable, notEphemeral := false, false
	expiration = expiration.UTC()

	resp, err := c.api.CreatePreAuthKeyWithResponse(ctx, clientv1.CreatePreAuthKeyJSONRequestBody{
		User:       &userID,
		Reusable:   &notReusable,
		Ephemeral:  &notEphemeral,
		Expiration: &expiration,
	})
	if err != nil {
		return PreAuthKey{}, transportError(op, err)
	}

	if resp.StatusCode() != http.StatusOK {
		return PreAuthKey{}, statusError(op, resp.StatusCode())
	}

	if resp.JSON200 == nil || resp.JSON200.PreAuthKey.Id == "" || resp.JSON200.PreAuthKey.Key == "" {
		return PreAuthKey{}, fmt.Errorf("%s: %w", op, ErrMalformedResponse)
	}

	return fromAPI(resp.JSON200.PreAuthKey), nil
}

// FindPreAuthKey looks a key up by ID. found is false when the instance no
// longer knows it (deleted, or the database was replaced).
func (c *Client) FindPreAuthKey(ctx context.Context, id string) (PreAuthKey, bool, error) {
	const op = "list pre-auth keys"

	resp, err := c.api.ListPreAuthKeysWithResponse(ctx)
	if err != nil {
		return PreAuthKey{}, false, transportError(op, err)
	}

	if resp.StatusCode() != http.StatusOK {
		return PreAuthKey{}, false, statusError(op, resp.StatusCode())
	}

	if resp.JSON200 == nil {
		return PreAuthKey{}, false, fmt.Errorf("%s: %w", op, ErrMalformedResponse)
	}

	for _, k := range resp.JSON200.PreAuthKeys {
		if k.Id == id {
			key := fromAPI(k)
			key.Key = "" // listings mask the key; never carry it around.

			return key, true, nil
		}
	}

	return PreAuthKey{}, false, nil
}

func fromAPI(k clientv1.PreAuthKey) PreAuthKey {
	return PreAuthKey{
		ID:         k.Id,
		Key:        k.Key,
		Used:       k.Used,
		Reusable:   k.Reusable,
		Ephemeral:  k.Ephemeral,
		Expiration: k.Expiration,
	}
}
