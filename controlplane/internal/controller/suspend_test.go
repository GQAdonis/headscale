package controller

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/workload"
)

// These tests cover tenant-instance "Suspend and resume" (task 4.1) on the
// fake client; suspend_envtest_test.go repeats them on a real API server
// as the operator.

func setSuspend(t *testing.T, c client.Client, name string, suspend bool) {
	t.Helper()

	tenant := getTenant(t, c, name)
	tenant.Spec.Suspend = suspend
	require.NoError(t, c.Update(context.Background(), tenant))
}

func getDeployment(t *testing.T, c client.Client, namespace string) *appsv1.Deployment {
	t.Helper()

	d := &appsv1.Deployment{}
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Namespace: namespace, Name: workload.DeploymentName}, d))

	return d
}

// markAvailable reports the Deployment's current spec as rolled out, as
// the Deployment controller would after a scale.
func markAvailable(t *testing.T, c client.Client, namespace string) {
	t.Helper()

	d := getDeployment(t, c, namespace)
	markDeploymentAvailable(d)
	require.NoError(t, c.Status().Update(context.Background(), d))
}

func getAlphaPVC(t *testing.T, c client.Client) *corev1.PersistentVolumeClaim {
	t.Helper()

	pvc := &corev1.PersistentVolumeClaim{}
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Namespace: alphaNS, Name: workload.PVCName}, pvc))

	return pvc
}

// requireNoKeyFailure fails if a key condition carries a failure: while
// suspended it may only be True (last value kept) or Unknown/Suspended.
func requireNoKeyFailure(t *testing.T, tenant *tenancyv1alpha1.Tenant) {
	t.Helper()

	for _, condType := range []string{tenancyv1alpha1.ConditionAdminKeyReady, tenancyv1alpha1.ConditionPreAuthKeyReady} {
		cond := meta.FindStatusCondition(tenant.Status.Conditions, condType)
		require.NotNil(t, cond, condType)
		require.NotEqual(t, metav1.ConditionFalse, cond.Status, "%s must not be failed while suspended: %s", condType, cond.Message)

		if cond.Status == metav1.ConditionUnknown {
			require.Equal(t, tenancyv1alpha1.ReasonSuspended, cond.Reason, condType)
		}
	}
}

// LC-4 oracle, first half: suspend scales to 0, sets Suspended=True and
// Ready=False/Suspended, keeps PVC, Secrets and route, and calls nothing on
// the instance.
func TestSuspendScalesToZeroAndSetsConditions(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	f := newInstanceFakes(t)
	r := newWiredReconciler(t, c, f)

	_, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)
	requireCondition(t, getTenant(t, c, "alpha"), tenancyv1alpha1.ConditionReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)

	callsBefore := f.hs.Calls(alphaNS)
	execBefore := len(f.exec.Calls())
	pvcUID := getAlphaPVC(t, c).UID
	preBefore := getSecret(t, c, PreAuthKeySecretName)

	setSuspend(t, c, "alpha", true)

	for range 2 { // the second pass shows a suspended tenant is stable
		res, err := reconcileTenant(t, r, "alpha")
		require.NoError(t, err)
		require.Zero(t, res.RequeueAfter)
	}

	tenant := getTenant(t, c, "alpha")
	requireCondition(t, tenant, tenancyv1alpha1.ConditionSuspended, metav1.ConditionTrue, tenancyv1alpha1.ReasonSuspended)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonSuspended)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionInstanceReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonSuspended)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionRouteReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
	requireNoKeyFailure(t, tenant)

	require.Equal(t, int32(0), *getDeployment(t, c, alphaNS).Spec.Replicas)
	require.Equal(t, pvcUID, getAlphaPVC(t, c).UID, "the PVC is kept")
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Namespace: alphaNS, Name: workload.RouteName}, &gatewayv1.HTTPRoute{}),
		"the route is kept while suspended")
	require.Equal(t, preBefore.Data, getSecret(t, c, PreAuthKeySecretName).Data)
	require.False(t, secretAbsent(t, c, AdminKeySecretName))

	require.Equal(t, callsBefore, f.hs.Calls(alphaNS), "no instance call (check, mint, rotate or expire) while suspended")
	require.Len(t, f.exec.Calls(), execBefore, "no admin key minted while suspended")
}

// A Tenant created suspended gets its namespace, database and a Deployment
// with 0 replicas, and no user or key at all.
func TestSuspendedTenantMintsNoKeys(t *testing.T) {
	tenant := newTenant("alpha")
	tenant.Spec.Suspend = true
	c := newFakeClient(t, tenant)
	f := newInstanceFakes(t)
	r := newWiredReconciler(t, c, f)

	_, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	got := getTenant(t, c, "alpha")
	requireCondition(t, got, tenancyv1alpha1.ConditionReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonSuspended)
	requireCondition(t, got, tenancyv1alpha1.ConditionDatabaseReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
	requireCondition(t, got, tenancyv1alpha1.ConditionAdminKeyReady, metav1.ConditionUnknown, tenancyv1alpha1.ReasonSuspended)
	requireCondition(t, got, tenancyv1alpha1.ConditionPreAuthKeyReady, metav1.ConditionUnknown, tenancyv1alpha1.ReasonSuspended)

	require.Equal(t, int32(0), *getDeployment(t, c, alphaNS).Spec.Replicas)
	require.Empty(t, f.exec.Calls())
	require.Zero(t, f.hs.Calls(alphaNS).CreatePreAuthKey)
	require.Zero(t, f.hs.Calls(alphaNS).CreateUser)
	require.True(t, secretAbsent(t, c, AdminKeySecretName))
	require.True(t, secretAbsent(t, c, PreAuthKeySecretName))
}

// LC-4 oracle, second half: resume restores 1 replica on the same PVC and
// the key stages keep the stored keys: the pre-auth key ID annotation is
// unchanged and no admin or pre-auth key is created.
func TestResumeRestoresReplicaWithoutMinting(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	f := newInstanceFakes(t)
	r := newWiredReconciler(t, c, f)

	_, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	pvcUID := getAlphaPVC(t, c).UID
	preBefore := getSecret(t, c, PreAuthKeySecretName)
	keyID := preBefore.Annotations[AnnotationPreAuthKeyID]
	adminBefore := getSecret(t, c, AdminKeySecretName).Data[AdminKeySecretKey]

	require.NotEmpty(t, keyID)

	setSuspend(t, c, "alpha", true)
	_, err = reconcileTenant(t, r, "alpha")
	require.NoError(t, err)
	require.Equal(t, int32(0), *getDeployment(t, c, alphaNS).Spec.Replicas)

	setSuspend(t, c, "alpha", false)
	_, err = reconcileTenant(t, r, "alpha")
	require.NoError(t, err)
	require.Equal(t, int32(1), *getDeployment(t, c, alphaNS).Spec.Replicas)

	// The Deployment controller reports the scaled-up spec as available.
	markAvailable(t, c, alphaNS)

	_, err = reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	tenant := getTenant(t, c, "alpha")
	requireCondition(t, tenant, tenancyv1alpha1.ConditionReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionSuspended, metav1.ConditionFalse, tenancyv1alpha1.ReasonResumed)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionAdminKeyReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionPreAuthKeyReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)

	pre := getSecret(t, c, PreAuthKeySecretName)
	require.Equal(t, keyID, pre.Annotations[AnnotationPreAuthKeyID], "pre-auth key ID annotation unchanged")
	require.Equal(t, preBefore.Data, pre.Data)
	require.Equal(t, adminBefore, getSecret(t, c, AdminKeySecretName).Data[AdminKeySecretKey])
	require.Equal(t, pvcUID, getAlphaPVC(t, c).UID, "resume uses the same PVC")

	calls := f.hs.Calls(alphaNS)
	require.Equal(t, 1, calls.CreatePreAuthKey, "no new pre-auth key")
	require.Equal(t, 1, calls.MintedAPIKeys, "no new admin key")
	require.Equal(t, 1, calls.CreateUser)
	require.Len(t, f.exec.Calls(), 1)
}

// A tenant that was never suspended carries no Suspended condition.
func TestNeverSuspendedTenantHasNoSuspendedCondition(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	r := newReconciler(t, c)

	_, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)
	require.Nil(t, meta.FindStatusCondition(getTenant(t, c, "alpha").Status.Conditions, tenancyv1alpha1.ConditionSuspended))
}

// Suspend still stops the instance, and Ready still reports Suspended, when
// a stage before the instance stage fails, and resume scales it back up once that stage recovers, although
// the fallback scale-down left the Deployment's spec-hash annotation
// unchanged.
func TestSuspendScalesDownWhenEarlierStageFails(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	f := newInstanceFakes(t)
	r := newWiredReconciler(t, c, f)
	fp := &fakeProvisioner{}
	r.NewProvisioner = fp.factory

	_, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	callsBefore := f.hs.Calls(alphaNS)

	fp.setErr(errors.New("postgres unreachable"))
	setSuspend(t, c, "alpha", true)

	_, _ = reconcileTenant(t, r, "alpha") // the database error is expected

	tenant := getTenant(t, c, "alpha")
	requireCondition(t, tenant, tenancyv1alpha1.ConditionSuspended, metav1.ConditionTrue, tenancyv1alpha1.ReasonSuspended)
	require.True(t, meta.IsStatusConditionFalse(tenant.Status.Conditions, tenancyv1alpha1.ConditionDatabaseReady))
	// Spec "Suspend and resume": Ready is False/Suspended while suspended,
	// even when another stage failed; the failed stage is named.
	requireCondition(t, tenant, tenancyv1alpha1.ConditionReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonSuspended)
	require.Contains(t, meta.FindStatusCondition(tenant.Status.Conditions, tenancyv1alpha1.ConditionReady).Message,
		tenancyv1alpha1.ConditionDatabaseReady+" is False")
	require.Equal(t, int32(0), *getDeployment(t, c, alphaNS).Spec.Replicas, "suspend applies despite the failed stage")
	require.Equal(t, callsBefore, f.hs.Calls(alphaNS))

	fp.setErr(nil)
	setSuspend(t, c, "alpha", false)

	_, err = reconcileTenant(t, r, "alpha")
	require.NoError(t, err)
	require.Equal(t, int32(1), *getDeployment(t, c, alphaNS).Spec.Replicas, "resume undoes the fallback scale-down")
}

// Delete takes precedence: a deleting Tenant patched to suspend: false
// stays at 0 replicas and its Deleting condition is unchanged.
func TestDeletingTenantStaysScaledDownOnResume(t *testing.T) {
	h := newDeleteHarness(t, newTenant("alpha"))

	setSuspend(t, h.c, "alpha", true)
	_, err := h.reconcile()
	require.NoError(t, err)

	h.delete()

	_, err = h.reconcile()
	require.NoError(t, err)

	deleting := meta.FindStatusCondition(h.tenant().Status.Conditions, tenancyv1alpha1.ConditionDeleting)
	require.NotNil(t, deleting)
	require.Equal(t, tenancyv1alpha1.ReasonGracePeriod, deleting.Reason)

	setSuspend(t, h.c, "alpha", false)

	_, err = h.reconcile()
	require.NoError(t, err)

	require.Equal(t, int32(0), *getDeployment(t, h.c, h.nsName).Spec.Replicas, "a deleting Tenant is never scaled back up")

	after := meta.FindStatusCondition(h.tenant().Status.Conditions, tenancyv1alpha1.ConditionDeleting)
	require.NotNil(t, after)
	// ObservedGeneration follows the spec edit; the rest must not move.
	require.Equal(t, deleting.Status, after.Status)
	require.Equal(t, deleting.Reason, after.Reason)
	require.Equal(t, deleting.Message, after.Message)
	require.True(t, deleting.LastTransitionTime.Equal(&after.LastTransitionTime), "Deleting did not transition")
}
