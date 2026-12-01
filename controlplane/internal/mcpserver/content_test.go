package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	clientv1 "github.com/juanfont/headscale/gen/client/v1"
)

// H6: keys created without an expiration get the CLI's defaults, never
// "no expiry"; past expirations are refused before anything is minted.
func TestKeyExpirationDefaults(t *testing.T) {
	f := newFixture(t)
	userID := f.hs.SeedUser(directNamespace, "hank")
	cs := connect(t, f.server(false, true, false, privileged))
	dir := t.TempDir()

	before := time.Now()

	res, text := call(t, cs, "preauthkey_create", map[string]any{"user": userID, "output_file": filepath.Join(dir, "pak")})
	require.False(t, res.IsError, text)

	var pak struct {
		PreAuthKey struct {
			Expiration *time.Time `json:"expiration"`
		} `json:"preAuthKey"`
	}
	require.NoError(t, json.Unmarshal([]byte(text), &pak))
	require.NotNil(t, pak.PreAuthKey.Expiration, "a pre-auth key must never be created without expiry")
	assert.WithinDuration(t, before.Add(time.Hour), *pak.PreAuthKey.Expiration, time.Minute)

	res, text = call(t, cs, "apikey_create", map[string]any{"output_file": filepath.Join(dir, "api")})
	require.False(t, res.IsError, text)

	var api struct {
		Expiration time.Time `json:"expiration"`
	}
	require.NoError(t, json.Unmarshal([]byte(text), &api))
	assert.WithinDuration(t, before.Add(90*24*time.Hour), api.Expiration, time.Minute)

	past := time.Now().Add(-time.Minute).Format(time.RFC3339)

	res, text = call(t, cs, "preauthkey_create", map[string]any{"user": userID, "expiration": past, "output_file": filepath.Join(dir, "pak2")})
	require.True(t, res.IsError, text)
	assert.Contains(t, text, "not in the future")

	res, text = call(t, cs, "apikey_create", map[string]any{"expiration": past, "output_file": filepath.Join(dir, "api2")})
	require.True(t, res.IsError, text)

	assert.Equal(t, 1, f.hs.Calls(directNamespace).CreatePreAuthKey)
	assert.Equal(t, 1, f.hs.AdminCalls(directNamespace).CreateAPIKey)
	assert.NoFileExists(t, filepath.Join(dir, "pak2"))
	assert.NoFileExists(t, filepath.Join(dir, "api2"))
}

func TestExpirationOrDefault(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name    string
		value   string
		want    time.Time
		wantErr bool
	}{
		{name: "default", value: "", want: now.Add(time.Hour)},
		{name: "future", value: "2026-12-01T00:00:00Z", want: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)},
		{name: "now", value: "2026-11-30T12:00:00Z", wantErr: true},
		{name: "past", value: "2026-11-29T12:00:00Z", wantErr: true},
		{name: "garbage", value: "next week", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := expirationOrDefault(tt.value, time.Hour, now)
			if tt.wantErr {
				require.ErrorIs(t, err, ErrInvalidArgument)

				return
			}

			require.NoError(t, err)
			assert.True(t, tt.want.Equal(got), "got %s", got)
		})
	}
}

// L5: apikey_create and apikeys_list show the same prefix form, and
// apikey_expire accepts either form for the same key.
func TestAPIKeyPrefixForms(t *testing.T) {
	f := newFixture(t)
	cs := connect(t, f.server(false, true, false, privileged))
	path := filepath.Join(t.TempDir(), "api")

	res, text := call(t, cs, "apikey_create", map[string]any{"output_file": path})
	require.False(t, res.IsError, text)

	var created struct {
		Prefix string `json:"prefix"`
	}
	require.NoError(t, json.Unmarshal([]byte(text), &created))
	assert.Regexp(t, `^hskey-api-[0-9a-f]{12}-\*\*\*$`, created.Prefix)

	res, text = call(t, cs, "apikeys_list", map[string]any{})
	require.False(t, res.IsError, text)
	assert.Contains(t, text, created.Prefix, "list must show the prefix in the form create returned")

	bare, err := apiKeyID("prefix", created.Prefix)
	require.NoError(t, err)

	res, text = call(t, cs, "apikey_expire", map[string]any{"prefix": created.Prefix, "confirm": bare + "0"})
	require.True(t, res.IsError, text)

	res, text = call(t, cs, "apikey_expire", map[string]any{"prefix": created.Prefix, "confirm": bare})
	require.False(t, res.IsError, text)
	assert.Contains(t, text, created.Prefix)
	assert.True(t, f.hs.APIKeyValid(directNamespace, f.directKey), "only the named key may be expired")
}

func TestAPIKeyID(t *testing.T) {
	for _, in := range []string{"0123456789ab", "hskey-api-0123456789ab-***", "hskey-api-0123456789ab"} {
		id, err := apiKeyID("prefix", in)
		require.NoError(t, err, in)
		assert.Equal(t, "0123456789ab", id)
	}

	id, err := apiKeyID("prefix", "abc1234***")
	require.NoError(t, err)
	assert.Equal(t, "abc1234", id)
	assert.Equal(t, "abc1234***", displayAPIKeyPrefix(id))

	for _, in := range []string{"", "hskey-api-", "ab-cd", "hskey-api-01/2-***"} {
		_, err := apiKeyID("prefix", in)
		require.ErrorIs(t, err, ErrInvalidArgument, in)
	}
}

// H7: a tag list must not be empty (headscale refuses it with 400).
func TestNodeSetTagsNeedsATag(t *testing.T) {
	f := newFixture(t)
	nodeID := f.hs.SeedNode(directNamespace, "server", "ivan")
	s := f.server(false, true, false)
	cs := connect(t, s)

	res, text := call(t, cs, "node_set_tags", map[string]any{"node_id": nodeID, "tags": []string{}})
	require.True(t, res.IsError, text)
	assert.Contains(t, text, "at least one tag")

	res, text = call(t, cs, "node_set_tags", map[string]any{"node_id": nodeID, "tags": []string{"tag:server"}})
	require.False(t, res.IsError, text)
	assert.Contains(t, text, "tag:server")

	// The fake enforces the server's rule too, so the client-side check
	// mirrors real behaviour.
	target, err := s.resolve(context.Background(), "")
	require.NoError(t, err)

	empty := []string{}
	resp, err := target.api.V1().SetTagsWithResponse(context.Background(), nodeID, clientv1.SetTagsJSONRequestBody{Tags: &empty})
	require.NoError(t, err)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode())
}

// L6: the purge time is truncated before it is compared, so a fractional
// input that rounds to the current purge time is refused.
func TestTenantExtendPurgeFractionalSeconds(t *testing.T) {
	purge := time.Now().UTC().Add(48 * time.Hour).Truncate(time.Second)
	f := newFixture(t, deletingTenant("gone", purge))
	cs := connect(t, f.server(false, false, true))

	fractional := purge.Add(500 * time.Millisecond).Format(time.RFC3339Nano)

	res, text := call(t, cs, "tenant_extend_purge", map[string]any{"name": "gone", "purge_after": fractional})
	require.True(t, res.IsError, text)
	assert.Equal(t, purge.Format(time.RFC3339), getTestTenant(t, f, "gone").Annotations["tenancy.know-me.tools/purge-after"])

	later := purge.Add(1500 * time.Millisecond).Format(time.RFC3339Nano)

	res, text = call(t, cs, "tenant_extend_purge", map[string]any{"name": "gone", "purge_after": later})
	require.False(t, res.IsError, text)
	assert.Equal(t, purge.Add(time.Second).Format(time.RFC3339), getTestTenant(t, f, "gone").Annotations["tenancy.know-me.tools/purge-after"])
}
