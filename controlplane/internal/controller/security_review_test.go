package controller

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/pgprovision"
)

// Fake-client tests for security review 6.4 (B1, H1, N7, H3, M3, N1). The
// envtest equivalents with real admission and RBAC are in
// security_envtest_test.go.

// Review 6.4 H1: a namespace labelled for the tenant but without this
// Tenant's UID annotation (pre-created by someone, or left by a deleted
// Tenant of the same name) is not adopted.
func TestEnsureNamespace_RefusesLabelledNamespaceWithoutUID(t *testing.T) {
	for name, annotations := range map[string]map[string]string{
		"no annotation": nil,
		"foreign uid":   {tenancyv1alpha1.AnnotationTenantUID: string(testTenantUID("someone-else"))},
		"empty uid":     {tenancyv1alpha1.AnnotationTenantUID: ""},
	} {
		t.Run(name, func(t *testing.T) {
			squatter := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
				Name: "tenant-alpha", Labels: namespaceLabels("alpha"), Annotations: annotations,
			}}
			c := newFakeClient(t, newTenant("alpha"), squatter)
			r := newReconciler(t, c)

			res, err := reconcileTenant(t, r, "alpha")
			require.NoError(t, err)
			require.Positive(t, res.RequeueAfter)

			tenant := getTenant(t, c, "alpha")
			requireCondition(t, tenant, tenancyv1alpha1.ConditionNamespaceReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonNamespaceConflict)
			require.Empty(t, tenant.Status.IPv4Prefix)

			err = c.Get(context.Background(), types.NamespacedName{Namespace: "tenant-alpha", Name: OperatorRoleBindingName}, &rbacv1.RoleBinding{})
			require.Error(t, err, "nothing may be bound in a namespace that is not adopted")
		})
	}
}

// Review 6.4 H1: the operator's own namespace (label and matching UID) is
// adopted, e.g. after an operator restart.
func TestEnsureNamespace_AdoptsMatchingUID(t *testing.T) {
	tenant := newTenant("alpha")
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: "tenant-alpha", Labels: namespaceLabels("alpha"), Annotations: tenantUIDAnnotation(tenant),
	}}
	c := newFakeClient(t, tenant, ns)
	r := newReconciler(t, c)

	_, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	requireCondition(t, getTenant(t, c, "alpha"), tenancyv1alpha1.ConditionNamespaceReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
}

// Review 6.4 H1: a namespace the operator creates carries the UID, and the
// tenant RoleBinding binds only the tenant workload role to the operator.
func TestEnsureNamespace_StampsUIDAndBindsTenantRole(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	r := newReconciler(t, c)
	r.OperatorServiceAccount = types.NamespacedName{Namespace: "controlplane-system", Name: "controlplane-operator"}

	_, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	ns := &corev1.Namespace{}
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Name: "tenant-alpha"}, ns))
	require.Equal(t, string(testTenantUID("alpha")), ns.Annotations[tenancyv1alpha1.AnnotationTenantUID])

	rb := &rbacv1.RoleBinding{}
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Namespace: "tenant-alpha", Name: OperatorRoleBindingName}, rb))
	require.Equal(t, rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: TenantWorkloadClusterRole}, rb.RoleRef)
	require.Equal(t, []rbacv1.Subject{{Kind: rbacv1.ServiceAccountKind, Name: "controlplane-operator", Namespace: "controlplane-system"}}, rb.Subjects)

	for _, name := range []string{DatabaseSecretName, AdminKeySecretName, PreAuthKeySecretName} {
		s := getSecret(t, c, name)
		require.Equal(t, string(testTenantUID("alpha")), s.Annotations[tenancyv1alpha1.AnnotationTenantUID], "Secret %s", name)
	}
}

// Review 6.4 B1: a RoleBinding controlplane-operator with another roleRef
// is never repaired; the namespace stage reports RBACConflict.
func TestEnsureTenantRBAC_RoleRefConflict(t *testing.T) {
	tenant := newTenant("alpha")
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: "tenant-alpha", Labels: namespaceLabels("alpha"), Annotations: tenantUIDAnnotation(tenant),
	}}
	foreign := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Namespace: "tenant-alpha", Name: OperatorRoleBindingName},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "cluster-admin"},
	}
	c := newFakeClient(t, tenant, ns, foreign)
	r := newReconciler(t, c)

	res, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)
	require.Equal(t, permanentFailureRequeue, res.RequeueAfter)
	requireCondition(t, getTenant(t, c, "alpha"), tenancyv1alpha1.ConditionNamespaceReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonRBACConflict)
}

// Review 6.4 N7: a headscale-db Secret that does not carry this Tenant's UID
// (planted before the operator wrote it) never chooses the role password.
func TestEnsureDatabase_IgnoresPasswordFromForeignSecret(t *testing.T) {
	tenant := newTenant("alpha")
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: "tenant-alpha", Labels: namespaceLabels("alpha"), Annotations: tenantUIDAnnotation(tenant),
	}}
	planted := pgprovision.GeneratePassword()
	foreign := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "tenant-alpha", Name: DatabaseSecretName, Labels: tenantLabels("alpha")},
		Data:       map[string][]byte{DatabaseKeyPass: []byte(planted)},
	}

	fp := &fakeProvisioner{}
	c := newFakeClient(t, tenant, ns, foreign)
	r := newDatabaseReconciler(t, c, fp)

	_, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	calls := fp.Calls()
	require.NotEmpty(t, calls)
	require.NotEqual(t, planted, calls[0].password, "a planted password must not be asserted on the role")
	require.Equal(t, string(tenant.UID), calls[0].ownerUID)

	secret := getDatabaseSecret(t, c, "tenant-alpha")
	require.Equal(t, calls[0].password, string(secret.Data[DatabaseKeyPass]))
	require.Equal(t, string(tenant.UID), secret.Annotations[tenancyv1alpha1.AnnotationTenantUID])

	// Now stamped, the operator's own password is reused.
	_, err = reconcileTenant(t, r, "alpha")
	require.NoError(t, err)
	require.Equal(t, calls[0].password, fp.Calls()[len(fp.Calls())-1].password)
}

// Review 6.4 H3 and M4: capacity exhaustion and a foreign-UID database are
// permanent refusals, not retried with backoff; the limit flag reaches the
// provisioner.
func TestEnsureDatabase_RefusesBeyondCapacity(t *testing.T) {
	for name, perr := range map[string]error{
		"capacity":         pgprovision.ErrCapacity,
		"foreign database": pgprovision.ErrForeignDatabase,
	} {
		t.Run(name, func(t *testing.T) {
			fp := &fakeProvisioner{}
			fp.setErr(errors.Join(perr, errors.New("detail")))
			c := newFakeClient(t, newTenant("alpha"))
			r := newDatabaseReconciler(t, c, fp)
			r.TenantDBConnectionLimit = 12

			res, err := reconcileTenant(t, r, "alpha")
			require.NoError(t, err, "a refusal is not retried with backoff")
			require.Equal(t, permanentFailureRequeue, res.RequeueAfter)
			requireCondition(t, getTenant(t, c, "alpha"), tenancyv1alpha1.ConditionDatabaseReady, metav1.ConditionFalse,
				tenancyv1alpha1.ReasonDatabaseRefused)
			require.Equal(t, 12, fp.limits[0])
		})
	}
}

// Final review (pgprovision): a busy capacity lock (lock_timeout) is
// transient: DatabaseUnavailable, returned for backoff, never a refusal.
func TestEnsureDatabase_CapacityLockBusyIsRetried(t *testing.T) {
	fp := &fakeProvisioner{}
	fp.setErr(fmt.Errorf("%w: lock timeout", pgprovision.ErrCapacityLockBusy))
	c := newFakeClient(t, newTenant("alpha"))
	r := newDatabaseReconciler(t, c, fp)

	_, err := reconcileTenant(t, r, "alpha")
	require.Error(t, err, "a busy lock is retried with backoff")
	requireCondition(t, getTenant(t, c, "alpha"), tenancyv1alpha1.ConditionDatabaseReady, metav1.ConditionFalse,
		tenancyv1alpha1.ReasonDatabaseUnavailable)
}

// Review 6.4 M3: while the instance's database is down, headscale answers
// 401 to the stored key; the operator must not mint a replacement.
func TestEnsureAdminKey_401WhileDBDown_NoMint(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	f := newInstanceFakes(t)
	r := newWiredReconciler(t, c, f)

	_, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	key := string(getSecret(t, c, AdminKeySecretName).Data[AdminKeySecretKey])

	f.hs.SetDatabaseDown(alphaNS, true)

	_, err = reconcileTenant(t, r, "alpha")
	require.Error(t, err, "an unready instance is retried with backoff")

	requireCondition(t, getTenant(t, c, "alpha"), tenancyv1alpha1.ConditionAdminKeyReady, metav1.ConditionFalse,
		tenancyv1alpha1.ReasonInstanceUnreachable)
	require.Len(t, f.exec.Calls(), 1, "no key may be minted while /health is failing")
	require.Equal(t, key, string(getSecret(t, c, AdminKeySecretName).Data[AdminKeySecretKey]))

	f.hs.SetDatabaseDown(alphaNS, false)

	_, err = reconcileTenant(t, r, "alpha")
	require.NoError(t, err)
	require.Len(t, f.exec.Calls(), 1, "the stored key works again; still no mint")
}

// Review 6.4 M3: when a key is replaced after a genuine 401, the replaced
// key is expired on the instance once the new one verifies.
func TestEnsureAdminKey_ReplacementExpiresOldKey(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	f := newInstanceFakes(t)
	r := newWiredReconciler(t, c, f)

	_, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	live := string(getSecret(t, c, AdminKeySecretName).Data[AdminKeySecretKey])

	// The stored key is now rejected (401) although the key with its
	// identifier is still live on the instance: replacing it must expire
	// that key, not leave it valid for its remaining 90 days.
	unknown := "hskey-api-" + apiKeyID(live) + "-" + "0000000000000000000000000000000000000000000000000000000000000000"
	secret := getSecret(t, c, AdminKeySecretName)
	secret.Data[AdminKeySecretKey] = []byte(unknown)
	require.NoError(t, c.Update(context.Background(), secret))

	_, err = reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	got := getSecret(t, c, AdminKeySecretName)
	newKey := string(got.Data[AdminKeySecretKey])
	require.NotEqual(t, unknown, newKey)
	require.Equal(t, apiKeyID(newKey), got.Annotations[AnnotationAdminKeyID])
	require.Empty(t, got.Annotations[AnnotationAdminKeyPendingExpire], "nothing may stay pending after a successful expiry")
	require.False(t, f.hs.APIKeyValid(alphaNS, live), "the replaced key must be expired on the instance")
	require.True(t, f.hs.APIKeyValid(alphaNS, newKey))
	require.Positive(t, f.hs.Calls(alphaNS).ExpiredAPIKeys)
	requireCondition(t, getTenant(t, c, "alpha"), tenancyv1alpha1.ConditionAdminKeyReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
}

// Review 6.4 M3: an expiry that fails is recorded and retried until it
// succeeds; meanwhile AdminKeyReady reports AdminKeyExpirePending.
func TestEnsureAdminKey_PendingExpireRetried(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	f := newInstanceFakes(t)
	r := newWiredReconciler(t, c, f)

	_, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	old := string(getSecret(t, c, AdminKeySecretName).Data[AdminKeySecretKey])

	// The stored key is rejected, yet still known (expiry pending).
	secret := getSecret(t, c, AdminKeySecretName)
	secret.Data[AdminKeySecretKey] = []byte("hskey-api-" + apiKeyID(old) + "-" + "1111111111111111111111111111111111111111111111111111111111111111")
	require.NoError(t, c.Update(context.Background(), secret))

	f.hs.SetFailExpire(alphaNS, true)

	_, err = reconcileTenant(t, r, "alpha")
	require.Error(t, err)

	requireCondition(t, getTenant(t, c, "alpha"), tenancyv1alpha1.ConditionAdminKeyReady, metav1.ConditionFalse,
		tenancyv1alpha1.ReasonAdminKeyExpirePending)
	require.Equal(t, apiKeyID(old), getSecret(t, c, AdminKeySecretName).Annotations[AnnotationAdminKeyPendingExpire])
	require.True(t, f.hs.APIKeyValid(alphaNS, old))

	f.hs.SetFailExpire(alphaNS, false)

	_, err = reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	require.Empty(t, getSecret(t, c, AdminKeySecretName).Annotations[AnnotationAdminKeyPendingExpire])
	require.False(t, f.hs.APIKeyValid(alphaNS, old), "the retried expiry must have removed the old key")
	require.Len(t, f.exec.Calls(), 2, "the retry expires; it does not mint again")
	requireCondition(t, getTenant(t, c, "alpha"), tenancyv1alpha1.ConditionAdminKeyReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
}

// Review 6.4 N1: a hung `headscale apikeys create` is cut off by the exec
// deadline instead of pinning a reconcile worker.
func TestMintAdminKeyExecTimeout(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	f := newInstanceFakes(t)
	f.exec.hang = true
	r := newWiredReconciler(t, c, f)
	r.ExecTimeout = 50 * time.Millisecond

	start := time.Now()
	_, err := reconcileTenant(t, r, "alpha")

	require.Error(t, err)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Less(t, time.Since(start), 5*time.Second)
	requireCondition(t, getTenant(t, c, "alpha"), tenancyv1alpha1.ConditionAdminKeyReady, metav1.ConditionFalse,
		tenancyv1alpha1.ReasonAdminKeyBootstrapFailed)
	require.Equal(t, DefaultExecTimeout, 30*time.Second)
}

func TestAPIKeyID(t *testing.T) {
	require.Equal(t, "0123456789ab", apiKeyID("hskey-api-0123456789ab-"+"abcdefghijklmnopqrstuvwxyz012345"))
	require.Equal(t, "Ab3_-xY", apiKeyID("Ab3_-xY.abcdefghijklmnopqrstuvwxyz"))
	require.Empty(t, apiKeyID("not-a-key"))
}

// Review 6.4 M3 (idempotence): headscale answers 200 when an already
// expired key is expired again (hscontrol/db/api_key.go updates the row),
// and 404 only for a deleted key. Either way the pending annotation is
// cleared and AdminKeyReady is True.
func TestEnsureAdminKey_ExpireAlreadyExpiredClearsPending(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	f := newInstanceFakes(t)
	r := newWiredReconciler(t, c, f)

	_, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	old := string(getSecret(t, c, AdminKeySecretName).Data[AdminKeySecretKey])

	// Someone expired the stored key on the instance: the next reconcile
	// sees 401, mints a replacement and expires the (already expired) key.
	f.hs.ExpireAPIKey(alphaNS, old)

	_, err = reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	got := getSecret(t, c, AdminKeySecretName)
	require.NotEqual(t, old, string(got.Data[AdminKeySecretKey]))
	require.Empty(t, got.Annotations[AnnotationAdminKeyPendingExpire])
	require.Equal(t, 1, f.hs.Calls(alphaNS).ExpiredAPIKeys, "the expiry call reached the instance and succeeded")
	requireCondition(t, getTenant(t, c, "alpha"), tenancyv1alpha1.ConditionAdminKeyReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)

	// A pending entry for a key the instance has already expired, left by
	// an interrupted reconcile, is cleared on the next pass.
	secret := getSecret(t, c, AdminKeySecretName)
	secret.Annotations[AnnotationAdminKeyPendingExpire] = apiKeyID(old)
	require.NoError(t, c.Update(context.Background(), secret))

	_, err = reconcileTenant(t, r, "alpha")
	require.NoError(t, err)
	require.Empty(t, getSecret(t, c, AdminKeySecretName).Annotations[AnnotationAdminKeyPendingExpire])
	requireCondition(t, getTenant(t, c, "alpha"), tenancyv1alpha1.ConditionAdminKeyReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
}
