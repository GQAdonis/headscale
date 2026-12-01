package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
)

var readTools = []string{
	"health", "users_list", "nodes_list", "node_get", "preauthkeys_list", "apikeys_list",
	"policy_get", "policy_check", "oauth_clients_list", "tenants_list", "tenant_get",
}

var mutatingTools = []string{
	"user_create", "user_rename", "user_delete",
	"node_rename", "node_expire", "node_delete", "node_set_tags",
	"preauthkey_create", "preauthkey_expire", "apikey_expire",
	"oauth_client_delete", "node_update_client",
	"tenant_create", "tenant_suspend", "tenant_resume", "tenant_delete", "tenant_extend_purge",
}

var privilegedTools = []string{
	"tenant_set_image", "policy_set", "node_approve_routes", "apikey_create", "oauth_client_create",
}

// Rule 4 and H2: --read-only registers only the read tools; privileged
// tools need --allow-privileged-writes, which --read-only overrides.
func TestToolRegistration(t *testing.T) {
	all := slices.Concat(readTools, mutatingTools, privilegedTools)

	tests := []struct {
		name       string
		readOnly   bool
		privileged bool
		want       []string
	}{
		{name: "read-only", readOnly: true, want: readTools},
		{name: "read-only wins over privileged", readOnly: true, privileged: true, want: readTools},
		{name: "default", want: slices.Concat(readTools, mutatingTools)},
		{name: "privileged", privileged: true, want: all},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			cs := connect(t, f.server(tt.readOnly, true, true, func(c *Config) { c.AllowPrivilegedWrites = tt.privileged }))

			assert.ElementsMatch(t, tt.want, toolNames(t, cs))
		})
	}
}

// Rule 1: destructive tools change nothing unless confirm matches.
func TestDestructiveToolsRequireConfirm(t *testing.T) {
	f := newFixture(t)
	userID := f.hs.SeedUser(directNamespace, "carol")
	nodeID := f.hs.SeedNode(directNamespace, "laptop", "dave")
	prefix := apiKeyPrefix(f.directKey)
	v2 := newV2Stub(t, f.directKey)

	tests := []struct {
		name      string
		v2        bool
		tool      string
		args      map[string]any
		unchanged func(t *testing.T)
	}{
		{
			name: "user_delete", tool: "user_delete",
			args:      map[string]any{"user_id": userID, "confirm": userID},
			unchanged: func(t *testing.T) { assert.Contains(t, f.hs.Users(directNamespace), "carol") },
		},
		{
			name: "node_delete", tool: "node_delete",
			args:      map[string]any{"node_id": nodeID, "confirm": "Laptop"},
			unchanged: func(t *testing.T) { assert.Contains(t, f.hs.NodeIDs(directNamespace), nodeID) },
		},
		{
			name: "apikey_expire", tool: "apikey_expire",
			args:      map[string]any{"prefix": prefix, "confirm": prefix + "x"},
			unchanged: func(t *testing.T) { assert.True(t, f.hs.APIKeyValid(directNamespace, f.directKey)) },
		},
		{
			name: "oauth_client_delete", v2: true, tool: "oauth_client_delete",
			args:      map[string]any{"client_id": "abc123", "confirm": ""},
			unchanged: func(t *testing.T) { assert.Zero(t, v2.deletes.Load()) },
		},
		{
			name: "tenant_delete", tool: "tenant_delete",
			args: map[string]any{"name": tenantName, "confirm": "alpha "},
			unchanged: func(t *testing.T) {
				var tenant tenancyv1alpha1.Tenant
				require.NoError(t, f.kube.Get(context.Background(), types.NamespacedName{Name: tenantName}, &tenant))
				assert.Nil(t, tenant.DeletionTimestamp)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := f.server(false, true, true)
			if tt.v2 {
				s.cfg.HeadscaleURL = v2.URL
			}

			res, text := call(t, connect(t, s), tt.tool, tt.args)
			require.True(t, res.IsError, "wrong confirm must fail: %s", text)
			assert.Contains(t, text, "confirm")
			tt.unchanged(t)
		})
	}

	assert.Zero(t, f.hs.AdminCalls(directNamespace).DeleteUser)
	assert.Zero(t, f.hs.AdminCalls(directNamespace).DeleteNode)
}

func TestDestructiveToolsWithConfirm(t *testing.T) {
	f := newFixture(t)
	userID := f.hs.SeedUser(directNamespace, "carol")
	nodeID := f.hs.SeedNode(directNamespace, "laptop", "dave")
	cs := connect(t, f.server(false, true, true))

	res, text := call(t, cs, "user_delete", map[string]any{"user_id": userID, "confirm": "carol"})
	require.False(t, res.IsError, text)
	assert.NotContains(t, f.hs.Users(directNamespace), "carol")

	res, text = call(t, cs, "node_delete", map[string]any{"node_id": nodeID, "confirm": "laptop"})
	require.False(t, res.IsError, text)
	assert.NotContains(t, f.hs.NodeIDs(directNamespace), nodeID)

	res, text = call(t, cs, "tenant_delete", map[string]any{"name": tenantName, "confirm": tenantName})
	require.False(t, res.IsError, text)
}

// Rule 2: minted secrets land in a new 0600 file, never in the result.
func TestMintedSecretsGoToFileOnly(t *testing.T) {
	f := newFixture(t)
	userID := f.hs.SeedUser(directNamespace, "erin")
	v2 := newV2Stub(t, f.directKey)
	dir := t.TempDir()

	tests := []struct {
		name   string
		v2     bool
		tool   string
		args   map[string]any
		secret func(t *testing.T, fileValue string) // asserts the file holds the live secret
	}{
		{
			name: "preauthkey_create", tool: "preauthkey_create",
			args: map[string]any{"user": userID, "reusable": true},
			secret: func(t *testing.T, v string) {
				assert.Contains(t, f.hs.PreAuthKeyValues(directNamespace), v)
			},
		},
		{
			name: "apikey_create", tool: "apikey_create",
			args:   map[string]any{},
			secret: func(t *testing.T, v string) { assert.True(t, f.hs.APIKeyValid(directNamespace, v)) },
		},
		{
			name: "oauth_client_create", v2: true, tool: "oauth_client_create",
			args:   map[string]any{"scopes": []string{"devices:core"}, "tags": []string{"tag:ci"}},
			secret: func(t *testing.T, v string) { assert.Equal(t, v2Secret, v) },
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := f.server(false, true, false, privileged)
			if tt.v2 {
				s.cfg.HeadscaleURL = v2.URL
			}

			path := filepath.Join(dir, tt.name+".key")
			tt.args["output_file"] = path

			res, text := call(t, connect(t, s), tt.tool, tt.args)
			require.False(t, res.IsError, text)

			data, err := os.ReadFile(path)
			require.NoError(t, err)

			value := strings.TrimSpace(string(data))
			require.NotEmpty(t, value)
			tt.secret(t, value)
			assert.NotContains(t, text, value, "secret must not appear in the result")
			assert.Contains(t, text, path)

			info, err := os.Stat(path)
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(secretFileMode), info.Mode().Perm())
			assert.NotContains(t, f.logs.String(), value, "secret must not be logged")
		})
	}
}

func TestOutputFileIsNeverOverwritten(t *testing.T) {
	f := newFixture(t)
	userID := f.hs.SeedUser(directNamespace, "frank")
	existing := filepath.Join(t.TempDir(), "taken.key")
	require.NoError(t, os.WriteFile(existing, []byte("keep me\n"), 0o600))

	tests := []struct {
		name string
		tool string
		args map[string]any
	}{
		{name: "existing preauthkey file", tool: "preauthkey_create", args: map[string]any{"user": userID, "output_file": existing}},
		{name: "existing apikey file", tool: "apikey_create", args: map[string]any{"output_file": existing}},
		{name: "relative path", tool: "apikey_create", args: map[string]any{"output_file": "relative.key"}},
		{name: "missing path", tool: "apikey_create", args: map[string]any{"output_file": ""}},
	}

	cs := connect(t, f.server(false, true, false, privileged))

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, text := call(t, cs, tt.tool, tt.args)
			require.True(t, res.IsError, text)
		})
	}

	data, err := os.ReadFile(existing)
	require.NoError(t, err)
	assert.Equal(t, "keep me\n", string(data))
	assert.Zero(t, f.hs.Calls(directNamespace).CreatePreAuthKey, "no key may be minted for an unusable path")
	assert.Zero(t, f.hs.AdminCalls(directNamespace).CreateAPIKey)
	assert.NoFileExists(t, "relative.key")
}

// Rule 2: listings never return key material.
func TestListingsRedactKeys(t *testing.T) {
	f := newFixture(t)
	userID := f.hs.SeedUser(directNamespace, "gina")
	cs := connect(t, f.server(false, true, false))

	_, _ = call(t, cs, "preauthkey_create", map[string]any{"user": userID, "output_file": filepath.Join(t.TempDir(), "k")})

	res, text := call(t, cs, "preauthkeys_list", map[string]any{})
	require.False(t, res.IsError, text)
	assert.NotContains(t, text, `"key"`)
	assert.NotContains(t, text, "hskey-auth-")

	for _, v := range f.hs.PreAuthKeyValues(directNamespace) {
		assert.NotContains(t, text, v)
	}

	res, text = call(t, cs, "apikeys_list", map[string]any{})
	require.False(t, res.IsError, text)
	assert.NotContains(t, text, f.directKey)
	assert.Contains(t, text, apiKeyPrefix(f.directKey))
}

// Rules 3 and 5: one log line per call, no secrets in logs or errors.
func TestLoggingAndErrorsCarryNoSecrets(t *testing.T) {
	f := newFixture(t)
	cs := connect(t, f.server(false, true, true))

	_, _ = call(t, cs, "health", map[string]any{})
	_, _ = call(t, cs, "health", map[string]any{"tenant": tenantName})
	_, _ = call(t, cs, "node_get", map[string]any{"node_id": "999"})

	logs := f.logs.String()
	assert.Equal(t, 3, strings.Count(logs, "tool call"), logs)
	assert.Contains(t, logs, "tool=health")
	assert.Contains(t, logs, "target=tenant/alpha")
	assert.Contains(t, logs, "outcome=ok")
	assert.Contains(t, logs, "outcome=error")
	assert.NotContains(t, logs, f.directKey)
	assert.NotContains(t, logs, f.tenantKey)
}

func TestErrorsScrubEchoedAdminKey(t *testing.T) {
	const key = "hskey-api-0123456789ab-supersecretvalue"

	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// headscale's v1 error body: {"code", "message", "details"}.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 3, "message": "bad header " + r.Header.Get("Authorization"), "details": []any{},
		})
	}))
	t.Cleanup(echo.Close)

	s := New(Config{HeadscaleURL: echo.URL, APIKey: key})
	res, text := call(t, connect(t, s), "users_list", map[string]any{})

	require.True(t, res.IsError)
	assert.NotContains(t, text, key)
	assert.Contains(t, text, "[redacted]")
}

const v2Secret = "hskey-client-abc123-0000secret0000"

// v2Stub serves the v2 keys resource for one admin key.
type v2Stub struct {
	*httptest.Server
	deletes atomic.Int32
}

func newV2Stub(t *testing.T, apiKey string) *v2Stub {
	t.Helper()

	stub := &v2Stub{}
	stub.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+apiKey {
			w.WriteHeader(http.StatusUnauthorized)

			return
		}

		w.Header().Set("Content-Type", "application/json")

		switch {
		case r.Method == http.MethodPost && r.URL.Path == keysPath:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "abc123", "keyType": "client", "key": v2Secret, "scopes": []string{"devices:core"}, "tags": []string{"tag:ci"},
			})
		case r.Method == http.MethodGet && r.URL.Path == keysPath:
			_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]any{{"id": "abc123", "keyType": "client"}, {"id": "7", "keyType": "auth"}}})
		case r.Method == http.MethodDelete && r.URL.Path == keysPath+"/abc123":
			stub.deletes.Add(1)
			_, _ = w.Write([]byte("{}"))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"not found","status":404}`))
		}
	}))
	t.Cleanup(stub.Close)

	return stub
}

func TestOAuthClients(t *testing.T) {
	stub := newV2Stub(t, "hskey-api-aaaaaaaaaaaa-bbbb")
	cs := connect(t, New(Config{HeadscaleURL: stub.URL, APIKey: "hskey-api-aaaaaaaaaaaa-bbbb"}))

	res, text := call(t, cs, "oauth_clients_list", map[string]any{})
	require.False(t, res.IsError, text)
	assert.Contains(t, text, "abc123")
	assert.NotContains(t, text, `"7"`, "auth keys are not OAuth clients")

	res, text = call(t, cs, "oauth_client_delete", map[string]any{"client_id": "abc123", "confirm": "abc123"})
	require.False(t, res.IsError, text)
	assert.Equal(t, int32(1), stub.deletes.Load())

	res, text = call(t, cs, "node_update_client", map[string]any{"node_id": "5"})
	require.True(t, res.IsError)
	assert.Contains(t, text, "not found")
}
