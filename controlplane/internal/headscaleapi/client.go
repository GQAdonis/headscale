// Package headscaleapi is the control plane's narrow client for one tenant
// instance's /api/v1, built on the generated client in gen/client/v1 (the
// only core package the control plane may import).
//
// The admin API key is sent as a Bearer header and never appears in errors.
// Response bodies are not copied into errors either: errors carry the
// operation and HTTP status only.
package headscaleapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	clientv1 "github.com/juanfont/headscale/gen/client/v1"
)

// DefaultTimeout bounds every request when New is given no HTTP client.
const DefaultTimeout = 10 * time.Second

var (
	// ErrUnauthorized means the instance rejected the API key (HTTP 401).
	ErrUnauthorized = errors.New("headscale api: api key rejected (401)")
	// ErrUnexpectedStatus wraps any other non-200 answer.
	ErrUnexpectedStatus = errors.New("headscale api: unexpected status")
	// ErrMalformedResponse means a 200 answer without the expected body.
	ErrMalformedResponse = errors.New("headscale api: malformed response")
)

// Client talks to one tenant instance with its admin API key.
type Client struct {
	api *clientv1.ClientWithResponses
}

// New returns a client for baseURL (for example
// http://headscale.tenant-alpha.svc:8080). A nil httpClient means a client
// with DefaultTimeout.
func New(baseURL, apiKey string, httpClient *http.Client) (*Client, error) {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: DefaultTimeout}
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

	return &Client{api: api}, nil
}

func statusError(op string, code int) error {
	if code == http.StatusUnauthorized {
		return fmt.Errorf("%s: %w", op, ErrUnauthorized)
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

// User is a headscale user.
type User struct {
	ID   string
	Name string
}

// EnsureUser returns the user called name, creating it if absent. created
// reports whether this call created it. Listing first keeps restarts from
// creating duplicates.
func (c *Client) EnsureUser(ctx context.Context, name string) (User, bool, error) {
	const op = "list users"

	list, err := c.api.ListUsersWithResponse(ctx, &clientv1.ListUsersParams{Name: &name})
	if err != nil {
		return User{}, false, transportError(op, err)
	}

	if list.StatusCode() != http.StatusOK {
		return User{}, false, statusError(op, list.StatusCode())
	}

	if list.JSON200 == nil {
		return User{}, false, fmt.Errorf("%s: %w", op, ErrMalformedResponse)
	}

	for _, u := range list.JSON200.Users {
		if u.Name == name {
			return User{ID: u.Id, Name: u.Name}, false, nil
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

	return User{ID: created.JSON200.User.Id, Name: created.JSON200.User.Name}, true, nil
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
