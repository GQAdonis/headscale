package controller

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/ipam"
	"github.com/juanfont/headscale/controlplane/internal/workload"
)

// Suspend and resume (task 4.1) on the security suite's API server, as the
// operator ServiceAccount with the shipped RBAC and admission. The suite's
// fake kubelet makes every operator Deployment available, including one at
// 0 replicas, so these tests assert spec.replicas, which is what the
// operator controls.

// suspendReconciler is an operator reconciler whose instance fakes the
// test can inspect.
func suspendReconciler(t *testing.T, s *securitySuite, clock *testClock) (*TenantReconciler, *instanceFakes) {
	t.Helper()

	alloc, err := ipam.NewAllocator(s.operator, s.operator, envLedgerKey)
	require.NoError(t, err)

	f := newInstanceFakes(t)
	r := &TenantReconciler{
		Client:         s.operator,
		APIReader:      s.operator,
		Allocator:      alloc,
		AdminSecret:    fakeAdminSecretKey,
		NewProvisioner: (&fakeProvisioner{}).factory,
		Clock:          clock.Now,
		Lifecycle:      LifecycleConfig{DeletionGracePeriod: testGrace},
	}
	f.wire(r)

	return r, f
}

func envSetSuspend(t *testing.T, s *securitySuite, name string, suspend bool) {
	t.Helper()

	ctx := context.Background()
	tenant := &tenancyv1alpha1.Tenant{}
	require.NoError(t, s.admin.Get(ctx, types.NamespacedName{Name: name}, tenant))

	tenant.Spec.Suspend = suspend
	require.NoError(t, s.admin.Update(ctx, tenant))
}

func envTenant(t *testing.T, s *securitySuite, name string) *tenancyv1alpha1.Tenant {
	t.Helper()

	tenant := &tenancyv1alpha1.Tenant{}
	require.NoError(t, s.admin.Get(context.Background(), types.NamespacedName{Name: name}, tenant))

	return tenant
}

func envGet(t *testing.T, s *securitySuite, namespace, name string, obj client.Object) {
	t.Helper()
	require.NoError(t, s.admin.Get(context.Background(), types.NamespacedName{Namespace: namespace, Name: name}, obj))
}

func envReplicas(t *testing.T, s *securitySuite, namespace string) int32 {
	t.Helper()

	d := &appsv1.Deployment{}
	envGet(t, s, namespace, workload.DeploymentName, d)

	return *d.Spec.Replicas
}

// LC-4 oracle at envtest level: suspend scales to 0 with Suspended=True and
// Ready=False/Suspended and calls nothing on the instance; resume restores
// 1 replica on the same PVC, keeps the pre-auth key ID annotation and mints
// no admin or pre-auth key.
func TestEnvtest_SuspendResume(t *testing.T) {
	s := requireSecuritySuite(t)
	ctx := context.Background()
	name := "suspend-op"
	ns := "tenant-" + name

	require.NoError(t, s.admin.Create(ctx, newTenant(name)))

	r, f := suspendReconciler(t, s, newTestClock())
	reconcileUntilReady(ctx, t, s, r, name)

	pvc := &corev1.PersistentVolumeClaim{}
	envGet(t, s, ns, workload.PVCName, pvc)

	pre := &corev1.Secret{}
	envGet(t, s, ns, PreAuthKeySecretName, pre)
	keyID := pre.Annotations[AnnotationPreAuthKeyID]
	require.NotEmpty(t, keyID)

	callsBefore := f.hs.Calls(ns)
	execBefore := len(f.exec.Calls())

	envSetSuspend(t, s, name, true)

	_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: name}})
	require.NoError(t, err)

	tenant := envTenant(t, s, name)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionSuspended, metav1.ConditionTrue, tenancyv1alpha1.ReasonSuspended)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonSuspended)
	requireNoKeyFailure(t, tenant)
	require.Equal(t, int32(0), envReplicas(t, s, ns))
	require.Equal(t, callsBefore, f.hs.Calls(ns), "no key checked, minted or rotated while suspended")
	require.Len(t, f.exec.Calls(), execBefore)

	envSetSuspend(t, s, name, false)
	reconcileUntilReady(ctx, t, s, r, name)

	tenant = envTenant(t, s, name)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionSuspended, metav1.ConditionFalse, tenancyv1alpha1.ReasonResumed)
	require.Equal(t, int32(1), envReplicas(t, s, ns))

	pvcAfter := &corev1.PersistentVolumeClaim{}
	envGet(t, s, ns, workload.PVCName, pvcAfter)
	require.Equal(t, pvc.UID, pvcAfter.UID, "resume uses the same PVC")

	preAfter := &corev1.Secret{}
	envGet(t, s, ns, PreAuthKeySecretName, preAfter)
	require.Equal(t, keyID, preAfter.Annotations[AnnotationPreAuthKeyID], "pre-auth key ID annotation unchanged")

	calls := f.hs.Calls(ns)
	require.Equal(t, callsBefore.CreatePreAuthKey, calls.CreatePreAuthKey, "no new pre-auth key")
	require.Equal(t, callsBefore.MintedAPIKeys, calls.MintedAPIKeys, "no new admin key")
	require.Len(t, f.exec.Calls(), execBefore)
}

// Delete takes precedence: a suspended Tenant that is deleted and then
// patched to suspend: false stays at 0 replicas, with Deleting unchanged.
func TestEnvtest_DeletingTenantIgnoresResume(t *testing.T) {
	s := requireSecuritySuite(t)
	ctx := context.Background()
	name := "suspend-del"
	ns := "tenant-" + name
	req := ctrl.Request{NamespacedName: types.NamespacedName{Name: name}}

	require.NoError(t, s.admin.Create(ctx, newTenant(name)))

	clock := newTestClock()
	r, _ := suspendReconciler(t, s, clock)
	reconcileUntilReady(ctx, t, s, r, name)

	envSetSuspend(t, s, name, true)

	_, err := r.Reconcile(ctx, req)
	require.NoError(t, err)
	require.Equal(t, int32(0), envReplicas(t, s, ns))

	require.NoError(t, s.admin.Delete(ctx, envTenant(t, s, name)))

	_, err = r.Reconcile(ctx, req)
	require.NoError(t, err)

	deleting := meta.FindStatusCondition(envTenant(t, s, name).Status.Conditions, tenancyv1alpha1.ConditionDeleting)
	require.NotNil(t, deleting)
	require.Equal(t, tenancyv1alpha1.ReasonGracePeriod, deleting.Reason)

	envSetSuspend(t, s, name, false)

	_, err = r.Reconcile(ctx, req)
	require.NoError(t, err)
	require.Equal(t, int32(0), envReplicas(t, s, ns), "a deleting Tenant is never scaled back up")

	after := meta.FindStatusCondition(envTenant(t, s, name).Status.Conditions, tenancyv1alpha1.ConditionDeleting)
	require.NotNil(t, after)
	require.Equal(t, deleting.Status, after.Status)
	require.Equal(t, deleting.Reason, after.Reason)
	require.Equal(t, deleting.Message, after.Message)
	require.True(t, deleting.LastTransitionTime.Equal(&after.LastTransitionTime), "Deleting did not transition")

	// Clean up: purge after the grace period.
	clock.Advance(testGrace)
	drivePurge(ctx, t, s, r, name)
}
