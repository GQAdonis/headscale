package headscaleapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/juanfont/headscale/controlplane/internal/fakeheadscale"
)

const ns = "tenant-alpha"

func newClient(t *testing.T, hs *fakeheadscale.Server, key string) *Client {
	t.Helper()

	c, err := New(hs.BaseURL(ns), key, hs.Client())
	require.NoError(t, err)

	return c
}

func TestHealthVerifiesKey(t *testing.T) {
	hs := fakeheadscale.New()
	t.Cleanup(hs.Close)

	key := hs.MintAPIKey(ns)
	require.NoError(t, newClient(t, hs, key).Health(context.Background()))

	err := newClient(t, hs, "hskey-api-wrong").Health(context.Background())
	require.ErrorIs(t, err, ErrUnauthorized)
	require.NotContains(t, err.Error(), "hskey-api-wrong", "errors must not carry the key")

	hs.RevokeAPIKeys(ns)
	require.ErrorIs(t, newClient(t, hs, key).Health(context.Background()), ErrUnauthorized)
}

func TestNonAuthErrorsAreNotUnauthorized(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"title":"Internal Server Error","status":500,"detail":"pinging database"}`))
	}))
	t.Cleanup(srv.Close)

	c, err := New(srv.URL, "k", srv.Client())
	require.NoError(t, err)

	err = c.Health(context.Background())
	require.ErrorIs(t, err, ErrUnexpectedStatus)
	require.NotErrorIs(t, err, ErrUnauthorized, "a 500 must never trigger a re-mint")
}

func TestEnsureUserIsIdempotent(t *testing.T) {
	hs := fakeheadscale.New()
	t.Cleanup(hs.Close)

	c := newClient(t, hs, hs.MintAPIKey(ns))
	ctx := context.Background()

	u, created, err := c.EnsureUser(ctx, "alpha")
	require.NoError(t, err)
	require.True(t, created)
	require.Equal(t, "alpha", u.Name)
	require.NotEmpty(t, u.ID)

	again, created, err := c.EnsureUser(ctx, "alpha")
	require.NoError(t, err)
	require.False(t, created)
	require.Equal(t, u, again)
	require.Equal(t, []string{"alpha"}, hs.Users(ns))
	require.Equal(t, 1, hs.Calls(ns).CreateUser)
}

func TestCreateAndFindPreAuthKey(t *testing.T) {
	hs := fakeheadscale.New()
	t.Cleanup(hs.Close)

	c := newClient(t, hs, hs.MintAPIKey(ns))
	ctx := context.Background()

	u, _, err := c.EnsureUser(ctx, "alpha")
	require.NoError(t, err)

	exp := time.Now().Add(24 * time.Hour)
	k, err := c.CreatePreAuthKey(ctx, u.ID, exp)
	require.NoError(t, err)
	require.NotEmpty(t, k.Key)
	require.False(t, k.Reusable, "pre-auth keys are single-use")
	require.False(t, k.Ephemeral)
	require.False(t, k.Expired(time.Now()))

	found, ok, err := c.FindPreAuthKey(ctx, k.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.Empty(t, found.Key, "listings never carry key values")
	require.False(t, found.Used)

	hs.MarkPreAuthKeysUsed(ns)
	found, ok, err = c.FindPreAuthKey(ctx, k.ID)
	require.NoError(t, err)
	require.True(t, ok)
	require.True(t, found.Used)

	hs.ExpirePreAuthKeys(ns)
	found, _, err = c.FindPreAuthKey(ctx, k.ID)
	require.NoError(t, err)
	require.True(t, found.Expired(time.Now()))

	hs.DeletePreAuthKeys(ns)
	_, ok, err = c.FindPreAuthKey(ctx, k.ID)
	require.NoError(t, err)
	require.False(t, ok)
}

func TestCreatePreAuthKeyUnknownUser(t *testing.T) {
	hs := fakeheadscale.New()
	t.Cleanup(hs.Close)

	_, err := newClient(t, hs, hs.MintAPIKey(ns)).CreatePreAuthKey(context.Background(), "999", time.Now().Add(time.Hour))
	require.ErrorIs(t, err, ErrUnexpectedStatus)
}
