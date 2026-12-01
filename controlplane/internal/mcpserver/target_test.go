package mcpserver

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/controller"
)

// The tenant admin Secret's name and data key must match what the operator
// writes.
func TestAdminKeySecretMatchesController(t *testing.T) {
	assert.Equal(t, controller.AdminKeySecretName, adminKeySecretName)
	assert.Equal(t, controller.AdminKeySecretKey, adminKeyDataKey)
}

func TestResolveTarget(t *testing.T) {
	unprovisioned := &tenancyv1alpha1.Tenant{ObjectMeta: metav1.ObjectMeta{Name: "beta"}}

	tests := []struct {
		name     string
		direct   bool
		withKube bool
		tenant   string
		// wantNamespace is the fake instance the call must reach.
		wantNamespace string
		wantErr       error
	}{
		{name: "tenant set uses tenant instance", direct: true, withKube: true, tenant: tenantName, wantNamespace: tenantNamespace},
		{name: "tenant set without direct target", withKube: true, tenant: tenantName, wantNamespace: tenantNamespace},
		{name: "tenant unset uses direct target", direct: true, withKube: true, wantNamespace: directNamespace},
		{name: "direct target without kubernetes", direct: true, wantNamespace: directNamespace},
		{name: "neither configured", withKube: true, wantErr: ErrNoTarget},
		{name: "nothing configured", wantErr: ErrNoTarget},
		{name: "tenant without kubernetes", direct: true, tenant: tenantName, wantErr: ErrNoKubernetes},
		{name: "unknown tenant", withKube: true, tenant: "gamma", wantErr: ErrTenantNotFound},
		{name: "tenant not provisioned", withKube: true, tenant: "beta", wantErr: ErrTenantNotReady},
		{name: "invalid tenant name", withKube: true, tenant: "Not_A_Name", wantErr: ErrInvalidArgument},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t, unprovisioned)
			s := f.server(false, tt.direct, tt.withKube)

			target, err := s.resolve(context.Background(), tt.tenant)
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)

				return
			}

			require.NoError(t, err)

			_, err = health(context.Background(), target, targetOnlyArgs{})
			require.NoError(t, err)
			assert.Equal(t, 1, f.hs.Calls(tt.wantNamespace).Health, "call must reach %s", tt.wantNamespace)
		})
	}
}

func TestNoTargetErrorNamesBothOptions(t *testing.T) {
	f := newFixture(t)
	cs := connect(t, f.server(false, false, true))

	res, text := call(t, cs, "users_list", map[string]any{})
	require.True(t, res.IsError)
	assert.Contains(t, text, "tenant")
	assert.Contains(t, text, "--headscale-url")
	assert.Contains(t, text, "--api-key-file")
}

func TestTenantSecretWithoutKey(t *testing.T) {
	f := newFixture(t)
	s := f.server(false, false, true)

	secret := adminSecret("")
	require.NoError(t, f.kube.Get(context.Background(), client.ObjectKeyFromObject(secret), secret))
	secret.Data = map[string][]byte{adminKeyDataKey: []byte("  \n")}
	require.NoError(t, f.kube.Update(context.Background(), secret))

	_, err := s.resolve(context.Background(), tenantName)
	require.ErrorIs(t, err, ErrTenantNotReady)
}

func TestKubeLoaderErrorIsReported(t *testing.T) {
	s := New(Config{Kube: func() (client.Client, error) { return nil, errors.New("no kubeconfig found") }})

	_, err := s.resolve(context.Background(), tenantName)
	require.ErrorIs(t, err, ErrNoKubernetes)
	assert.Contains(t, err.Error(), "no kubeconfig found")
}
