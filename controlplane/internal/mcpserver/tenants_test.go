package mcpserver

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
)

const validDigest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func getTestTenant(t *testing.T, f *fixture, name string) *tenancyv1alpha1.Tenant {
	t.Helper()

	var tenant tenancyv1alpha1.Tenant
	require.NoError(t, f.kube.Get(context.Background(), types.NamespacedName{Name: name}, &tenant))

	return &tenant
}

func TestTenantCreateValidatesName(t *testing.T) {
	tests := []struct {
		name    string
		tenant  string
		wantErr string
	}{
		{name: "valid", tenant: "acme-corp"},
		{name: "empty", tenant: "", wantErr: "empty"},
		{name: "uppercase", tenant: "Acme", wantErr: "DNS label"},
		{name: "underscore", tenant: "acme_corp", wantErr: "DNS label"},
		{name: "leading hyphen", tenant: "-acme", wantErr: "DNS label"},
		{name: "too long", tenant: strings.Repeat("a", 41), wantErr: "exceeds 40"},
		{name: "reserved", tenant: "derp", wantErr: "reserved"},
		{name: "reserved controlplane", tenant: "controlplane", wantErr: "reserved"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			cs := connect(t, f.server(false, false, true))

			res, text := call(t, cs, "tenant_create", map[string]any{"name": tt.tenant})
			if tt.wantErr == "" {
				require.False(t, res.IsError, text)
				assert.Equal(t, tt.tenant, getTestTenant(t, f, tt.tenant).Name)

				return
			}

			require.True(t, res.IsError, text)
			assert.Contains(t, text, tt.wantErr)

			var list tenancyv1alpha1.TenantList
			require.NoError(t, f.kube.List(context.Background(), &list))
			assert.Len(t, list.Items, 1, "only the fixture tenant may exist")
		})
	}
}

func TestValidImage(t *testing.T) {
	tests := []struct {
		image string
		ok    bool
	}{
		{image: "ghcr.io/juanfont/headscale@" + validDigest, ok: true},
		{image: "ghcr.io/juanfont/headscale:0.27.0@" + validDigest, ok: true},
		{image: "localhost:5000/headscale@" + validDigest, ok: true},
		{image: "ghcr.io/juanfont/headscale:0.27.0", ok: false},
		{image: "ghcr.io/juanfont/headscale@sha256:ABCDEF", ok: false},
		{image: "ghcr.io/juanfont/headscale@" + strings.ToUpper(validDigest), ok: false},
		{image: "ghcr.io/juanfont/headscale@" + validDigest + "0", ok: false},
		{image: "ghcr.io/x y@" + validDigest, ok: false},
		{image: strings.Repeat("a", 500) + "@" + validDigest, ok: false},
	}

	for _, tt := range tests {
		t.Run(tt.image, func(t *testing.T) {
			err := validImage(tt.image)
			if tt.ok {
				assert.NoError(t, err)
			} else {
				assert.ErrorIs(t, err, ErrInvalidArgument)
			}
		})
	}
}

func TestTenantSetImage(t *testing.T) {
	f := newFixture(t)
	cs := connect(t, f.server(false, false, true, privileged, func(c *Config) {
		c.AllowedImageRepositories = []string{"ghcr.io/juanfont/headscale"}
	}))
	image := "ghcr.io/juanfont/headscale@" + validDigest

	res, text := call(t, cs, "tenant_set_image", map[string]any{"name": tenantName, "image": "ghcr.io/juanfont/headscale:latest"})
	require.True(t, res.IsError, text)
	assert.Empty(t, getTestTenant(t, f, tenantName).Spec.HeadscaleImage)

	res, text = call(t, cs, "tenant_set_image", map[string]any{"name": tenantName, "image": image})
	require.False(t, res.IsError, text)
	assert.Equal(t, image, getTestTenant(t, f, tenantName).Spec.HeadscaleImage)

	res, text = call(t, cs, "tenant_set_image", map[string]any{"name": tenantName, "image": ""})
	require.False(t, res.IsError, text)
	assert.Empty(t, getTestTenant(t, f, tenantName).Spec.HeadscaleImage)
}

func TestTenantSuspendResume(t *testing.T) {
	f := newFixture(t)
	cs := connect(t, f.server(false, false, true))

	res, text := call(t, cs, "tenant_suspend", map[string]any{"name": tenantName})
	require.False(t, res.IsError, text)
	assert.True(t, getTestTenant(t, f, tenantName).Spec.Suspend)

	res, text = call(t, cs, "tenant_resume", map[string]any{"name": tenantName})
	require.False(t, res.IsError, text)
	assert.False(t, getTestTenant(t, f, tenantName).Spec.Suspend)
}

func TestTenantGetAndList(t *testing.T) {
	f := newFixture(t)
	cs := connect(t, f.server(true, false, true))

	res, text := call(t, cs, "tenant_get", map[string]any{"name": tenantName})
	require.False(t, res.IsError, text)
	assert.Contains(t, text, tenantHost)
	assert.Contains(t, text, `"type":"Ready"`)
	assert.Contains(t, text, `"reason":"Succeeded"`)
	assert.NotContains(t, text, f.tenantKey)

	res, text = call(t, cs, "tenants_list", map[string]any{})
	require.False(t, res.IsError, text)
	assert.Contains(t, text, `"ready":"True"`)
}

func deletingTenant(name string, purgeAfter time.Time) *tenancyv1alpha1.Tenant {
	t := readyTenant(name)
	now := metav1.Now()
	t.DeletionTimestamp = &now
	t.Finalizers = []string{tenancyv1alpha1.DeletionGuardFinalizer}
	t.Status.PurgeAfter = &metav1.Time{Time: purgeAfter}
	t.Annotations = map[string]string{tenancyv1alpha1.AnnotationPurgeAfter: purgeAfter.UTC().Format(time.RFC3339)}

	return t
}

func TestTenantExtendPurge(t *testing.T) {
	purge := time.Now().UTC().Add(48 * time.Hour).Truncate(time.Second)

	tests := []struct {
		name    string
		tenant  string
		when    string
		wantErr bool
	}{
		{name: "later time", tenant: "gone", when: purge.Add(24 * time.Hour).Format(time.RFC3339)},
		{name: "same time", tenant: "gone", when: purge.Format(time.RFC3339), wantErr: true},
		{name: "earlier time", tenant: "gone", when: purge.Add(-time.Hour).Format(time.RFC3339), wantErr: true},
		{name: "not RFC 3339", tenant: "gone", when: "tomorrow", wantErr: true},
		{name: "tenant not deleting", tenant: tenantName, when: purge.Add(24 * time.Hour).Format(time.RFC3339), wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, deletingTenant("gone", purge))
			cs := connect(t, f.server(false, false, true))

			res, text := call(t, cs, "tenant_extend_purge", map[string]any{"name": tt.tenant, "purge_after": tt.when})

			got := getTestTenant(t, f, tt.tenant).Annotations[tenancyv1alpha1.AnnotationPurgeAfter]
			if tt.wantErr {
				require.True(t, res.IsError, text)

				return
			}

			require.False(t, res.IsError, text)
			assert.Equal(t, tt.when, got)
		})
	}
}
