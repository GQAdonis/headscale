package controller

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/ipam"
	"github.com/juanfont/headscale/controlplane/internal/workload"
)

// On a real API server (with restricted Pod Security admission on the
// tenant namespace, which the fake kubelet's pod must pass), a Tenant
// converges to Ready with its workload, admin key and pre-auth key; a
// restarted operator then creates nothing new (spec "Idempotent reconcile")
// and no key value appears outside the tenant's Secrets.
func TestEnvInstanceBootstrapAndRestart(t *testing.T) {
	s := requireEnvSuite(t)
	ctx := context.Background()

	const name, ns = "env-hs", "tenant-env-hs"

	createTenant(t, s.client, name)
	tenant := waitReady(t, s.client, name)

	require.Equal(t, AdminKeySecretName, tenant.Status.AdminKeySecret)
	require.Equal(t, PreAuthKeySecretName, tenant.Status.PreAuthKeySecret)
	require.Equal(t, "env-hs.know-me.tools", tenant.Status.Hostname)

	d := &appsv1.Deployment{}
	require.NoError(t, s.client.Get(ctx, types.NamespacedName{Namespace: ns, Name: workload.DeploymentName}, d))
	require.Equal(t, appsv1.RecreateDeploymentStrategyType, d.Spec.Strategy.Type)

	pod := &corev1.Pod{}
	require.NoError(t, s.client.Get(ctx, types.NamespacedName{Namespace: ns, Name: "headscale-sim"}, pod),
		"the pod template must pass the namespace's restricted Pod Security admission")

	admin := &corev1.Secret{}
	require.NoError(t, s.client.Get(ctx, types.NamespacedName{Namespace: ns, Name: AdminKeySecretName}, admin))
	adminKey := string(admin.Data[AdminKeySecretKey])
	require.NotEmpty(t, adminKey)

	pre := &corev1.Secret{}
	require.NoError(t, s.client.Get(ctx, types.NamespacedName{Namespace: ns, Name: PreAuthKeySecretName}, pre))
	preKey := string(pre.Data[PreAuthKeySecretKey])
	require.NotEmpty(t, preKey)

	before := s.fakes.hs.Calls(ns)
	require.Equal(t, 1, before.MintedAPIKeys)
	require.Equal(t, 1, before.CreateUser)
	require.Equal(t, 1, before.CreatePreAuthKey)

	// Operator restart: a reconciler sharing nothing in memory.
	alloc, err := ipam.NewAllocator(s.client, s.client, envLedgerKey)
	require.NoError(t, err)

	restarted := &TenantReconciler{
		Client:         s.client,
		APIReader:      s.client,
		Allocator:      alloc,
		AdminSecret:    fakeAdminSecretKey,
		NewProvisioner: envProvisioner.factory,
	}
	s.fakes.wire(restarted)

	_, err = restarted.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: name}})
	require.NoError(t, err)

	after := s.fakes.hs.Calls(ns)
	require.Equal(t, 1, after.MintedAPIKeys, "no new API key")
	require.Equal(t, 1, after.CreateUser, "no new user")
	require.Equal(t, 1, after.CreatePreAuthKey, "no new pre-auth key")

	require.NoError(t, s.client.Get(ctx, types.NamespacedName{Namespace: ns, Name: AdminKeySecretName}, admin))
	require.Equal(t, adminKey, string(admin.Data[AdminKeySecretKey]))
	require.NoError(t, s.client.Get(ctx, types.NamespacedName{Namespace: ns, Name: PreAuthKeySecretName}, pre))
	require.Equal(t, preKey, string(pre.Data[PreAuthKeySecretKey]))

	// Key values exist only in their own Secrets: not in status, not in any
	// other Secret, ConfigMap or Tenant.
	tenant = waitReady(t, s.client, name)
	raw, err := json.Marshal(tenant)
	require.NoError(t, err)
	require.NotContains(t, string(raw), adminKey)
	require.NotContains(t, string(raw), preKey)

	secrets := &corev1.SecretList{}
	require.NoError(t, s.client.List(ctx, secrets))

	for i := range secrets.Items {
		sec := &secrets.Items[i]
		if sec.Namespace == ns && (sec.Name == AdminKeySecretName || sec.Name == PreAuthKeySecretName) {
			continue
		}

		for _, v := range sec.Data {
			require.NotEqual(t, adminKey, string(v), "admin key copied into %s/%s", sec.Namespace, sec.Name)
			require.NotEqual(t, preKey, string(v), "pre-auth key copied into %s/%s", sec.Namespace, sec.Name)
		}
	}

	cms := &corev1.ConfigMapList{}
	require.NoError(t, s.client.List(ctx, cms))

	for i := range cms.Items {
		for _, v := range cms.Items[i].Data {
			require.NotContains(t, v, adminKey)
			require.NotContains(t, v, preKey)
		}
	}

	require.Equal(t, name, admin.Labels[tenancyv1alpha1.LabelTenant])
}
