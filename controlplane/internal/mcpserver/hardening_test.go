package mcpserver

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
)

const (
	trustedImage = "ghcr.io/juanfont/headscale@" + validDigest
	otherImage   = "docker.io/attacker/headscale@" + validDigest
)

// H2: tenant_set_image only accepts repositories on the allowlist.
func TestTenantSetImageAllowlist(t *testing.T) {
	tests := []struct {
		name         string
		allowed      []string
		runningImage string
		image        string
		wantErr      bool
	}{
		{name: "configured allowlist admits", allowed: []string{"ghcr.io/juanfont/"}, image: trustedImage},
		{name: "configured allowlist refuses", allowed: []string{"ghcr.io/juanfont/"}, image: otherImage, wantErr: true},
		{name: "default admits the running repository", runningImage: "ghcr.io/juanfont/headscale:0.28@" + validDigest, image: trustedImage},
		{name: "default refuses another repository", runningImage: trustedImage, image: otherImage, wantErr: true},
		{name: "default refuses when nothing runs yet", image: trustedImage, wantErr: true},
		{name: "clearing is always allowed", image: ""},
		{name: "clearing allowed with a strict list", allowed: []string{"ghcr.io/none/"}, runningImage: trustedImage, image: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			setStatus(t, f, func(st *tenancyv1alpha1.TenantStatus) { st.HeadscaleImage = tt.runningImage })

			cs := connect(t, f.server(false, false, true, privileged, func(c *Config) { c.AllowedImageRepositories = tt.allowed }))
			res, text := call(t, cs, "tenant_set_image", map[string]any{"name": tenantName, "image": tt.image})

			got := getTestTenant(t, f, tenantName).Spec.HeadscaleImage
			if tt.wantErr {
				require.True(t, res.IsError, text)
				assert.Contains(t, text, "not allowed")
				assert.Empty(t, got)

				return
			}

			require.False(t, res.IsError, text)
			assert.Equal(t, tt.image, got)
		})
	}
}

func TestTenantCreateImageNeedsPrivilegeAndAllowlist(t *testing.T) {
	tests := []struct {
		name    string
		opts    []func(*Config)
		image   string
		wantErr bool
	}{
		{name: "default refuses an image", image: trustedImage, wantErr: true},
		{name: "privileged without allowlist refuses", opts: []func(*Config){privileged}, image: trustedImage, wantErr: true},
		{
			name:  "privileged with allowlist admits",
			opts:  []func(*Config){privileged, func(c *Config) { c.AllowedImageRepositories = []string{"ghcr.io/juanfont/headscale"} }},
			image: trustedImage,
		},
		{
			name:  "allowlist refuses another repository",
			opts:  []func(*Config){privileged, func(c *Config) { c.AllowedImageRepositories = []string{"ghcr.io/juanfont/headscale"} }},
			image: otherImage, wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			cs := connect(t, f.server(false, false, true, tt.opts...))

			res, text := call(t, cs, "tenant_create", map[string]any{"name": "newco", "headscale_image": tt.image})
			assert.Equal(t, tt.wantErr, res.IsError, text)
		})
	}
}

func setStatus(t *testing.T, f *fixture, mutate func(*tenancyv1alpha1.TenantStatus)) {
	t.Helper()

	tenant := getTestTenant(t, f, tenantName)
	mutate(&tenant.Status)
	require.NoError(t, f.kube.Status().Update(context.Background(), tenant))
}

// M1: status.hostname must be the tenant's own.
func TestCheckHostname(t *testing.T) {
	tests := []struct {
		name       string
		host       string
		baseDomain string
		wantErr    error
	}{
		{name: "pinned match", host: "alpha.example.test", baseDomain: "example.test"},
		{name: "pinned mismatch", host: "alpha.attacker.net", baseDomain: "example.test", wantErr: ErrHostnameMismatch},
		{name: "pinned other tenant", host: "beta.example.test", baseDomain: "example.test", wantErr: ErrHostnameMismatch},
		{name: "unpinned prefix match", host: "alpha.example.test"},
		{name: "unpinned wrong label", host: "evilalpha.example.test", wantErr: ErrHostnameMismatch},
		{name: "unpinned bare name", host: "alpha", wantErr: ErrHostnameMismatch},
		{name: "unpinned with port", host: "alpha.example.test:8443", wantErr: ErrHostnameMismatch},
		{name: "unpinned with path", host: "alpha.example.test/x", wantErr: ErrHostnameMismatch},
		{name: "unpinned with userinfo", host: "alpha.x@evil.net", wantErr: ErrHostnameMismatch},
		{name: "empty", host: "", wantErr: ErrTenantNotReady},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := checkHostname(tenantName, tt.host, tt.baseDomain)
			if tt.wantErr == nil {
				assert.NoError(t, err)
			} else {
				assert.ErrorIs(t, err, tt.wantErr)
			}
		})
	}
}

func TestResolveRefusesHostnameMismatch(t *testing.T) {
	f := newFixture(t)
	setStatus(t, f, func(st *tenancyv1alpha1.TenantStatus) { st.Hostname = "alpha.attacker.net" })

	s := f.server(false, false, true, func(c *Config) { c.BaseDomain = "example.test" })
	_, err := s.resolve(context.Background(), tenantName)
	require.ErrorIs(t, err, ErrHostnameMismatch)
	assert.Zero(t, f.hs.Calls(tenantNamespace).Health)
}

// M1: the namespace and Secret are derived, whatever status claims.
func TestResolveIgnoresStatusNamespaceAndSecret(t *testing.T) {
	f := newFixture(t)
	decoy := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "decoy", Name: "decoy-admin"},
		Data:       map[string][]byte{adminKeyDataKey: []byte(f.directKey)},
	}
	require.NoError(t, f.kube.Create(context.Background(), decoy))
	setStatus(t, f, func(st *tenancyv1alpha1.TenantStatus) {
		st.Namespace = "decoy"
		st.AdminKeySecret = "decoy-admin"
	})

	target, err := f.server(false, false, true).resolve(context.Background(), tenantName)
	require.NoError(t, err)
	assert.Equal(t, f.tenantKey, target.apiKey, "must read Secret headscale-admin in tenant-alpha")

	_, err = health(context.Background(), target, targetOnlyArgs{})
	require.NoError(t, err)
	assert.Equal(t, 1, f.hs.Calls(tenantNamespace).Health)
}

// L2: the output_file's parent must be private to this user.
func TestOutputFileParentChecks(t *testing.T) {
	base := t.TempDir()

	open := filepath.Join(base, "open")
	require.NoError(t, os.Mkdir(open, 0o700))
	require.NoError(t, os.Chmod(open, 0o777)) //nolint:gosec // the unsafe directory under test.

	groupWritable := filepath.Join(base, "group")
	require.NoError(t, os.Mkdir(groupWritable, 0o700))
	require.NoError(t, os.Chmod(groupWritable, 0o770)) //nolint:gosec // the unsafe directory under test.

	private := filepath.Join(base, "private")
	require.NoError(t, os.Mkdir(private, 0o700))

	linkTarget := filepath.Join(base, "link-target")
	require.NoError(t, os.Mkdir(linkTarget, 0o700))

	link := filepath.Join(base, "link")
	require.NoError(t, os.Symlink(linkTarget, link))

	tests := []struct {
		name    string
		path    string
		wantErr error
	}{
		{name: "private directory", path: filepath.Join(private, "k")},
		{name: "world-writable directory", path: filepath.Join(open, "k"), wantErr: ErrUnsafeOutputDir},
		{name: "group-writable directory", path: filepath.Join(groupWritable, "k"), wantErr: ErrUnsafeOutputDir},
		{name: "symlinked directory", path: filepath.Join(link, "k"), wantErr: ErrUnsafeOutputDir},
		{name: "missing directory", path: filepath.Join(base, "missing", "k"), wantErr: ErrUnsafeOutputDir},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file, err := createSecretFile(tt.path)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				assert.NoFileExists(t, tt.path)

				return
			}

			require.NoError(t, err)
			require.NoError(t, file.write("secret"))
		})
	}
}

// L3: plain http only to loopback, or with --insecure-http.
func TestValidateDirectURL(t *testing.T) {
	tests := []struct {
		url      string
		insecure bool
		wantErr  bool
	}{
		{url: "https://hs.example.com"},
		{url: "http://127.0.0.1:8080"},
		{url: "http://localhost:8080"},
		{url: "http://[::1]:8080"},
		{url: "http://hs.example.com", wantErr: true},
		{url: "http://10.0.0.5:8080", wantErr: true},
		{url: "http://hs.example.com", insecure: true},
		{url: "ftp://hs.example.com", wantErr: true},
		{url: "https://user:pw@hs.example.com", wantErr: true},
		{url: "hs.example.com", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.url, func(t *testing.T) {
			err := ValidateDirectURL(tt.url, tt.insecure)
			if tt.wantErr {
				require.ErrorIs(t, err, ErrInsecureURL)
				assert.NotContains(t, err.Error(), "pw")
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// L4: ids are validated before any request is built.
func TestIDsAreValidated(t *testing.T) {
	tests := []struct {
		tool string
		args map[string]any
	}{
		{tool: "node_get", args: map[string]any{"node_id": "1/../2"}},
		{tool: "node_rename", args: map[string]any{"node_id": "abc", "new_name": "x"}},
		{tool: "node_delete", args: map[string]any{"node_id": "1?x=2", "confirm": "x"}},
		{tool: "node_update_client", args: map[string]any{"node_id": "../user/1"}},
		{tool: "user_delete", args: map[string]any{"user_id": "one", "confirm": "one"}},
		{tool: "user_rename", args: map[string]any{"user_id": "1 ", "new_name": "x"}},
		{tool: "preauthkey_create", args: map[string]any{"user": "1;2", "output_file": "/nonexistent/k"}},
		{tool: "preauthkey_expire", args: map[string]any{"id": "-1"}},
		{tool: "apikey_expire", args: map[string]any{"prefix": "ab-cd", "confirm": "ab-cd"}},
		{tool: "oauth_client_delete", args: map[string]any{"client_id": "x/y", "confirm": "x/y"}},
	}

	f := newFixture(t)
	cs := connect(t, f.server(false, true, false))

	for _, tt := range tests {
		t.Run(tt.tool, func(t *testing.T) {
			res, text := call(t, cs, tt.tool, tt.args)
			require.True(t, res.IsError, text)
			assert.Contains(t, text, "must")
		})
	}

	assert.Zero(t, f.hs.Calls(directNamespace).Unauthorized)
	assert.Zero(t, f.hs.AdminCalls(directNamespace).DeleteNode)
	assert.Zero(t, f.hs.AdminCalls(directNamespace).DeleteUser)
}
