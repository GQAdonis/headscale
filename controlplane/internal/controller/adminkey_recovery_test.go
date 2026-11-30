package controller

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/podexec"
)

// Final review W-06 (a minted admin key whose Secret write failed must not
// stay valid and untracked), W-07 (stable AdminKeyReady after replacement)
// and the W-08 test debt (rotation, steady state, RoleBinding drift).

// recordingExecutor remembers every admin key the wrapped executor minted,
// so a test can count the operator-minted keys still valid on the instance.
type recordingExecutor struct {
	inner PodExecutor

	mu   sync.Mutex
	keys []string
}

func (e *recordingExecutor) Exec(ctx context.Context, req podexec.Request) (podexec.Result, error) {
	res, err := e.inner.Exec(ctx, req)
	if err == nil {
		if key, perr := parseAPIKey(res.Stdout); perr == nil {
			e.mu.Lock()
			e.keys = append(e.keys, key)
			e.mu.Unlock()
		}
	}

	return res, err
}

func (e *recordingExecutor) minted() []string {
	e.mu.Lock()
	defer e.mu.Unlock()

	return append([]string(nil), e.keys...)
}

// validMinted counts the keys rec minted that the instance still accepts.
func validMinted(f *instanceFakes, rec *recordingExecutor) int {
	n := 0

	for _, key := range rec.minted() {
		if f.hs.APIKeyValid(alphaNS, key) {
			n++
		}
	}

	return n
}

// adminKeyFaults makes writes of Secret headscale-admin and patches of the
// tenant namespace fail while the respective flag is set.
type adminKeyFaults struct {
	failSecretWrite    atomic.Bool
	failNamespacePatch atomic.Bool
}

func (f *adminKeyFaults) interceptor() interceptor.Funcs {
	funcs := kubeletInterceptor()
	create := funcs.Create
	isAdminSecret := func(obj client.Object) bool {
		s, ok := obj.(*corev1.Secret)

		return ok && s.Name == AdminKeySecretName && f.failSecretWrite.Load()
	}

	funcs.Create = func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
		if isAdminSecret(obj) {
			return errors.New("injected: secret create failed")
		}

		return create(ctx, c, obj, opts...)
	}
	funcs.Update = func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
		if isAdminSecret(obj) {
			return errors.New("injected: secret update failed")
		}

		return c.Update(ctx, obj, opts...)
	}
	funcs.Patch = func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
		if _, ok := obj.(*corev1.Namespace); ok && f.failNamespacePatch.Load() {
			return errors.New("injected: namespace patch failed")
		}

		// A real API client fails once its context is done; the fake
		// client would not.
		if err := ctx.Err(); err != nil {
			return err
		}

		return c.Patch(ctx, obj, patch, opts...)
	}

	return funcs
}

func newAdminKeyFaultReconciler(t *testing.T, faults *adminKeyFaults) (client.Client, *TenantReconciler, *instanceFakes, *recordingExecutor) {
	t.Helper()

	c := newFakeClientWith(t, faults.interceptor(), newTenant("alpha"))
	f := newInstanceFakes(t)
	r := newWiredReconciler(t, c, f)
	rec := &recordingExecutor{inner: f.exec}
	r.Executor = rec

	return c, r, f, rec
}

func orphanedKeyAnnotation(t *testing.T, c client.Client) string {
	t.Helper()

	ns := &corev1.Namespace{}
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Name: alphaNS}, ns))

	return ns.Annotations[AnnotationAdminKeyOrphaned]
}

// Spec "Secret write fails after mint": the key is expired at once, the
// next successful reconcile leaves exactly one valid minted key, and no key
// value reaches status or logs.
func TestEnsureAdminKey_SecretWriteFailureExpiresMintedKey(t *testing.T) {
	ctx, logs := logCapture()
	faults := &adminKeyFaults{}
	faults.failSecretWrite.Store(true)
	c, r, f, rec := newAdminKeyFaultReconciler(t, faults)

	_, err := reconcileAlpha(ctx, t, r)
	require.Error(t, err, "the failed write is a transient error")

	require.Len(t, rec.minted(), 1)
	require.Zero(t, validMinted(f, rec), "the key whose Secret write failed must be expired")
	require.Empty(t, orphanedKeyAnnotation(t, c), "nothing to record: the key was expired")
	requireCondition(t, getTenant(t, c, "alpha"), tenancyv1alpha1.ConditionAdminKeyReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonAPIError)

	faults.failSecretWrite.Store(false)

	_, err = reconcileAlpha(ctx, t, r)
	require.NoError(t, err)

	require.Len(t, rec.minted(), 2)
	require.Equal(t, 1, validMinted(f, rec), "exactly one operator-minted admin key stays valid")
	require.True(t, f.hs.APIKeyValid(alphaNS, string(getSecret(t, c, AdminKeySecretName).Data[AdminKeySecretKey])))
	requireCondition(t, getTenant(t, c, "alpha"), tenancyv1alpha1.ConditionAdminKeyReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
	requireNoSecretValues(t, getTenant(t, c, "alpha"), logs.String(), rec.minted()...)
}

// When the immediate expiry also fails, the key's identifier (not the key)
// is recorded on the namespace and expired by the next reconcile, which
// then clears the record.
func TestEnsureAdminKey_SecretWriteAndExpiryFailureRecordedOnNamespace(t *testing.T) {
	ctx, logs := logCapture()
	faults := &adminKeyFaults{}
	faults.failSecretWrite.Store(true)
	c, r, f, rec := newAdminKeyFaultReconciler(t, faults)
	f.hs.SetFailExpire(alphaNS, true)

	_, err := reconcileAlpha(ctx, t, r)
	require.Error(t, err)

	orphan := rec.minted()[0]
	require.Equal(t, apiKeyID(orphan), orphanedKeyAnnotation(t, c))
	require.True(t, f.hs.APIKeyValid(alphaNS, orphan), "expiry failed, so the key is still valid until the next reconcile")

	faults.failSecretWrite.Store(false)
	f.hs.SetFailExpire(alphaNS, false)

	_, err = reconcileAlpha(ctx, t, r)
	require.NoError(t, err)

	require.False(t, f.hs.APIKeyValid(alphaNS, orphan), "the recorded key must be expired by the next reconcile")
	require.Equal(t, 1, validMinted(f, rec))
	require.Empty(t, orphanedKeyAnnotation(t, c), "the record is cleared once the key is expired")
	require.Empty(t, getSecret(t, c, AdminKeySecretName).Annotations[AnnotationAdminKeyPendingExpire])
	requireCondition(t, getTenant(t, c, "alpha"), tenancyv1alpha1.ConditionAdminKeyReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
	requireNoSecretValues(t, getTenant(t, c, "alpha"), logs.String(), rec.minted()...)
}

// A recorded identifier is also expired when the stored key is valid (no
// new mint), using the stored key.
func TestEnsureAdminKey_OrphanExpiredWithStoredKey(t *testing.T) {
	faults := &adminKeyFaults{}
	c, r, f, rec := newAdminKeyFaultReconciler(t, faults)

	_, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	// A key minted outside any Secret, recorded as orphaned.
	orphan := f.hs.MintAPIKey(alphaNS)
	ns := &corev1.Namespace{}
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Name: alphaNS}, ns))
	ns.Annotations[AnnotationAdminKeyOrphaned] = apiKeyID(orphan)
	require.NoError(t, c.Update(context.Background(), ns))

	_, err = reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	require.False(t, f.hs.APIKeyValid(alphaNS, orphan))
	require.Empty(t, orphanedKeyAnnotation(t, c))
	require.Len(t, rec.minted(), 1, "the stored key stays; nothing new is minted")
}

// If neither expiring nor recording works, the stage fails loudly with the
// key's identifier only.
func TestEnsureAdminKey_UnrecoverableOrphanIsReported(t *testing.T) {
	ctx, logs := logCapture()
	faults := &adminKeyFaults{}
	faults.failSecretWrite.Store(true)
	faults.failNamespacePatch.Store(true)
	c, r, f, rec := newAdminKeyFaultReconciler(t, faults)
	f.hs.SetFailExpire(alphaNS, true)

	_, err := reconcileAlpha(ctx, t, r)
	require.Error(t, err)

	tenant := getTenant(t, c, "alpha")
	cond := meta.FindStatusCondition(tenant.Status.Conditions, tenancyv1alpha1.ConditionAdminKeyReady)
	require.NotNil(t, cond)
	require.Equal(t, metav1.ConditionFalse, cond.Status)
	require.Contains(t, cond.Message, apiKeyID(rec.minted()[0]))
	require.Contains(t, cond.Message, "stays valid")
	requireNoSecretValues(t, tenant, logs.String()+err.Error(), rec.minted()...)
}

// W-07: the reconcile after a successful replacement leaves AdminKeyReady,
// and the Tenant's status as a whole, unchanged.
func TestEnsureAdminKey_StableStatusAfterReplacement(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	f := newInstanceFakes(t)
	r := newWiredReconciler(t, c, f)

	_, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	// The stored key is rejected (401) while its identifier is still live:
	// the next reconcile replaces it and expires the old key.
	live := string(getSecret(t, c, AdminKeySecretName).Data[AdminKeySecretKey])
	secret := getSecret(t, c, AdminKeySecretName)
	secret.Data[AdminKeySecretKey] = []byte("hskey-api-" + apiKeyID(live) + "-" + "2222222222222222222222222222222222222222222222222222222222222222")
	require.NoError(t, c.Update(context.Background(), secret))

	_, err = reconcileTenant(t, r, "alpha")
	require.NoError(t, err)
	require.False(t, f.hs.APIKeyValid(alphaNS, live))

	before := getTenant(t, c, "alpha")
	replaced := meta.FindStatusCondition(before.Status.Conditions, tenancyv1alpha1.ConditionAdminKeyReady)
	require.NotNil(t, replaced)
	require.Equal(t, metav1.ConditionTrue, replaced.Status)

	_, err = reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	after := getTenant(t, c, "alpha")
	steady := meta.FindStatusCondition(after.Status.Conditions, tenancyv1alpha1.ConditionAdminKeyReady)
	require.Equal(t, replaced.Message, steady.Message)
	require.Equal(t, replaced.Status, steady.Status)
	require.Equal(t, before.ResourceVersion, after.ResourceVersion, "no status rewrite after a replacement")
}

// W-08: a verified stored key is neither re-minted nor rewritten.
func TestEnsureAdminKey_SteadyStateNoMintNoWrite(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	f := newInstanceFakes(t)
	r := newWiredReconciler(t, c, f)

	_, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	version := getSecret(t, c, AdminKeySecretName).ResourceVersion
	execs := len(f.exec.Calls())

	for range 3 {
		_, err := reconcileTenant(t, r, "alpha")
		require.NoError(t, err)
	}

	require.Len(t, f.exec.Calls(), execs, "no exec while the stored key verifies")
	require.Equal(t, version, getSecret(t, c, AdminKeySecretName).ResourceVersion)
	require.Zero(t, f.hs.Calls(alphaNS).ExpiredAPIKeys)
}

// W-08: subjects of the tenant RoleBinding edited out of band are restored
// on the next reconcile; roleRef stays the workload role.
func TestEnsureTenantRBAC_SubjectDriftRestored(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	r := newReconciler(t, c)

	_, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	ctx := context.Background()
	key := types.NamespacedName{Namespace: alphaNS, Name: OperatorRoleBindingName}
	rb := &rbacv1.RoleBinding{}
	require.NoError(t, c.Get(ctx, key, rb))

	want := rb.Subjects
	rb.Subjects = append(rb.Subjects, rbacv1.Subject{Kind: rbacv1.ServiceAccountKind, Name: "intruder", Namespace: "default"})
	require.NoError(t, c.Update(ctx, rb))

	_, err = reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	got := &rbacv1.RoleBinding{}
	require.NoError(t, c.Get(ctx, key, got))
	require.Equal(t, want, got.Subjects)
	require.Equal(t, TenantWorkloadClusterRole, got.RoleRef.Name)
	requireCondition(t, getTenant(t, c, "alpha"), tenancyv1alpha1.ConditionNamespaceReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
}

// Final-review finding: an expiry that hangs until its deadline must not
// take the namespace record's time with it; the identifier is still
// recorded and expired by the next reconcile.
func TestEnsureAdminKey_HungExpiryStillRecordedOnNamespace(t *testing.T) {
	prev := orphanCleanupTimeout
	orphanCleanupTimeout = 300 * time.Millisecond

	t.Cleanup(func() { orphanCleanupTimeout = prev })

	ctx, _ := logCapture()
	faults := &adminKeyFaults{}
	faults.failSecretWrite.Store(true)
	c, r, f, rec := newAdminKeyFaultReconciler(t, faults)
	f.hs.SetHangExpire(alphaNS, true)
	t.Cleanup(func() { f.hs.SetHangExpire(alphaNS, false) })

	_, err := reconcileAlpha(ctx, t, r)
	require.Error(t, err)

	orphan := rec.minted()[0]
	require.Equal(t, apiKeyID(orphan), orphanedKeyAnnotation(t, c), "the hung expiry must not prevent the record")

	faults.failSecretWrite.Store(false)
	f.hs.SetHangExpire(alphaNS, false)

	_, err = reconcileAlpha(ctx, t, r)
	require.NoError(t, err)
	require.False(t, f.hs.APIKeyValid(alphaNS, orphan), "the recorded key must be expired by the next reconcile")
	require.Empty(t, orphanedKeyAnnotation(t, c))
}
