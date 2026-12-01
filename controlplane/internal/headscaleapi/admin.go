package headscaleapi

import (
	"net/http"

	clientv1 "github.com/juanfont/headscale/gen/client/v1"
)

// V1 returns the generated /api/v1 client, with the Bearer key, the body
// cap and the no-redirect rule already applied. It is for admin tooling
// (cmd/headscale-mcp) that needs operations beyond the narrow set this
// package wraps; callers check status codes with StatusError.
func (c *Client) V1() *clientv1.ClientWithResponses { return c.api }

// HTTPClient returns the bounded HTTP client (body cap, no redirects) the
// Client uses. It carries no credentials: callers that reuse it for other
// paths set their own Authorization header.
func (c *Client) HTTPClient() *http.Client { return c.http }

// BaseURL returns the instance URL without a trailing slash.
func (c *Client) BaseURL() string { return c.baseURL }

// StatusError maps a non-200 status to the package's errors (ErrUnauthorized,
// ErrNotFound, ErrUnexpectedStatus), naming op and the status only.
func StatusError(op string, code int) error { return statusError(op, code) }
