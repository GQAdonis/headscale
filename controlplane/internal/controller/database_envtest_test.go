package controller

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/types"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/pgprovision"
)

// On a real API server, Ready implies DatabaseReady, the headscale-db
// Secret exists only in the tenant's namespace, and status holds no
// password.
func TestEnvDatabaseSecretInTenantNamespace(t *testing.T) {
	s := requireEnvSuite(t)
	ctx := context.Background()

	createTenant(t, s.client, "env-db")
	tenant := waitReady(t, s.client, "env-db")

	require.True(t, meta.IsStatusConditionTrue(tenant.Status.Conditions, tenancyv1alpha1.ConditionDatabaseReady))
	require.Equal(t, "hs_env_db", tenant.Status.DatabaseName)

	secret := &corev1.Secret{}
	require.NoError(t, s.client.Get(ctx, types.NamespacedName{Namespace: "tenant-env-db", Name: DatabaseSecretName}, secret))
	require.Equal(t, "env-db", secret.Labels[tenancyv1alpha1.LabelTenant])
	require.Equal(t, "hs_env_db", string(secret.Data[DatabaseKeyName]))

	password := string(secret.Data[DatabaseKeyPass])
	require.NoError(t, pgprovision.ValidatePassword(password))
	requireStatusHasNoPassword(t, tenant, password)

	all := &corev1.SecretList{}
	require.NoError(t, s.client.List(ctx, all))

	for i := range all.Items {
		other := &all.Items[i]
		if other.Namespace == "tenant-env-db" {
			continue
		}

		for _, v := range other.Data {
			require.NotEqual(t, password, string(v), "password copied into %s/%s", other.Namespace, other.Name)
		}
	}
}
