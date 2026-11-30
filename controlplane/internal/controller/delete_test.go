package controller

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/ipam"
	"github.com/juanfont/headscale/controlplane/internal/pgprovision"
	"github.com/juanfont/headscale/controlplane/internal/workload"
)

// These tests drive the deletion lifecycle (release-tenant-resources 3.3)
// against the fake client; delete_envtest_test.go repeats the essential
// cases on a real API server with the shipped RBAC and admission.

const testGrace = time.Hour

// testClock is a settable clock for the reconciler.
type testClock struct {
	mu  sync.Mutex
	now time.Time
}

// newTestClock starts at the current second: the instance stages compare
// key expiries the fakes compute from real time.
func newTestClock() *testClock {
	return &testClock{now: time.Now().UTC().Truncate(time.Second)}
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.now
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.now = c.now.Add(d)
}

// AtLeast moves the clock forward to t when it is behind it. The API
// server stamps deletionTimestamp from the real clock, which may have
// passed a second boundary since the test clock was read; the grace clock
// never starts before deletionTimestamp, so tests align the two.
func (c *testClock) AtLeast(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// metav1.Time decodes in the local zone; keep the clock in UTC like
	// newTestClock, so formatted times compare equal to the operator's.
	if t.After(c.now) {
		c.now = t.UTC()
	}
}

// fakeReleaser wraps a real releaser (the allocator) with failure
// injection, an effect counter and a check run before every Release.
type fakeReleaser struct {
	inner PrefixReleaser

	mu           sync.Mutex
	releaseErr   error
	allocatedErr error
	releases     int
	// beforeRelease runs before each Release reaches the inner releaser;
	// tests use it to assert the purge order invariant.
	beforeRelease func()
}

func (f *fakeReleaser) Release(ctx context.Context, tenant string) error {
	f.mu.Lock()
	check, err := f.beforeRelease, f.releaseErr
	f.mu.Unlock()

	if check != nil {
		check()
	}

	if err != nil {
		return err
	}

	if err := f.inner.Release(ctx, tenant); err != nil {
		return err
	}

	f.mu.Lock()
	f.releases++
	f.mu.Unlock()

	return nil
}

func (f *fakeReleaser) Allocated(ctx context.Context, tenant string) (bool, error) {
	f.mu.Lock()
	err := f.allocatedErr
	f.mu.Unlock()

	if err != nil {
		return false, err
	}

	return f.inner.Allocated(ctx, tenant)
}

func (f *fakeReleaser) LedgerExists(ctx context.Context) (bool, error) {
	return f.inner.LedgerExists(ctx)
}

func (f *fakeReleaser) Quarantined(ctx context.Context) ([]ipam.QuarantineRecord, error) {
	return f.inner.Quarantined(ctx)
}

func (f *fakeReleaser) set(releaseErr, allocatedErr error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.releaseErr, f.allocatedErr = releaseErr, allocatedErr
}

func (f *fakeReleaser) Releases() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.releases
}

// deleteHarness is a provisioned (Ready) tenant whose deletion the test
// drives with a fake clock.
type deleteHarness struct {
	t      *testing.T
	c      client.Client
	r      *TenantReconciler
	fp     *fakeProvisioner
	rel    *fakeReleaser
	clock  *testClock
	name   string
	nsName string
	// nsDeleteErr, when set, fails namespace deletes (step 2 injection).
	nsDeleteErr error
	// deleteHook, when set, runs before every delete and can fail it.
	deleteHook func(ctx context.Context, c client.WithWatch, obj client.Object) error
	// statusPatches records every Tenant status patch, in order.
	statusPatches []tenancyv1alpha1.TenantStatus
	mu            sync.Mutex
}

func newDeleteHarness(t *testing.T, tenant *tenancyv1alpha1.Tenant, objs ...client.Object) *deleteHarness {
	t.Helper()

	h := &deleteHarness{t: t, name: tenant.Name, nsName: "tenant-" + tenant.Name, clock: newTestClock(), fp: &fakeProvisioner{}}

	objs = append(namespaceGuardFixtures(), objs...)
	base := newFakeClient(t, append([]client.Object{tenant}, objs...)...)
	h.c = interceptor.NewClient(base.(client.WithWatch), interceptor.Funcs{
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			h.mu.Lock()
			hook := h.deleteHook
			h.mu.Unlock()

			if hook != nil {
				if err := hook(ctx, c, obj); err != nil {
					return err
				}
			}

			if _, ok := obj.(*corev1.Namespace); ok {
				h.mu.Lock()
				err := h.nsDeleteErr
				h.mu.Unlock()

				if err != nil {
					return err
				}
			}

			return c.Delete(ctx, obj, opts...)
		},
		SubResourcePatch: func(ctx context.Context, c client.Client, subResource string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
			if err := c.SubResource(subResource).Patch(ctx, obj, patch, opts...); err != nil {
				return err
			}

			if tenant, ok := obj.(*tenancyv1alpha1.Tenant); ok && subResource == "status" {
				h.mu.Lock()
				h.statusPatches = append(h.statusPatches, *tenant.Status.DeepCopy())
				h.mu.Unlock()
			}

			return nil
		},
	})

	h.r = newReconciler(t, h.c)
	h.r.NewProvisioner = h.fp.factory
	h.r.Clock = h.clock.Now
	h.r.Lifecycle = LifecycleConfig{DeletionGracePeriod: testGrace}
	h.rel = &fakeReleaser{inner: h.r.Allocator}
	h.r.Releaser = h.rel

	_, _ = reconcileTenant(t, h.r, h.name)

	return h
}

func (h *deleteHarness) setNamespaceDeleteErr(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.nsDeleteErr = err
}

func (h *deleteHarness) reconcile() (ctrl.Result, error) {
	h.t.Helper()

	return reconcileTenant(h.t, h.r, h.name)
}

// delete deletes the Tenant and aligns the test clock with its
// deletionTimestamp (see testClock.AtLeast).
func (h *deleteHarness) delete() {
	h.t.Helper()
	require.NoError(h.t, h.c.Delete(context.Background(), getTenant(h.t, h.c, h.name)))

	if deleted := h.tenant().DeletionTimestamp; deleted != nil {
		h.clock.AtLeast(deleted.Time)
	}
}

func (h *deleteHarness) tenant() *tenancyv1alpha1.Tenant {
	h.t.Helper()

	return getTenant(h.t, h.c, h.name)
}

func (h *deleteHarness) allocated() bool {
	h.t.Helper()

	ok, err := h.r.Allocator.Allocated(context.Background(), h.name)
	require.NoError(h.t, err)

	return ok
}

func (h *deleteHarness) namespaceExists() bool {
	h.t.Helper()

	err := h.c.Get(context.Background(), types.NamespacedName{Name: h.nsName}, &corev1.Namespace{})
	if apierrors.IsNotFound(err) {
		return false
	}

	require.NoError(h.t, err)

	return true
}

func (h *deleteHarness) tenantGone() bool {
	h.t.Helper()

	err := h.c.Get(context.Background(), types.NamespacedName{Name: h.name}, &tenancyv1alpha1.Tenant{})

	return apierrors.IsNotFound(err)
}

// purgeToCompletion reconciles until the Tenant is gone.
func (h *deleteHarness) purgeToCompletion() {
	h.t.Helper()

	for range 10 {
		if h.tenantGone() {
			return
		}

		_, err := h.reconcile()
		require.NoError(h.t, err)
	}

	require.True(h.t, h.tenantGone(), "tenant not purged: %+v", h.tenant().Status.Conditions)
}

// holdNamespace adds a finalizer so a deleted namespace stays Terminating.
func (h *deleteHarness) holdNamespace() {
	h.t.Helper()

	ns := &corev1.Namespace{}
	require.NoError(h.t, h.c.Get(context.Background(), types.NamespacedName{Name: h.nsName}, ns))
	controllerutil.AddFinalizer(ns, "test.know-me.tools/hold")
	require.NoError(h.t, h.c.Update(context.Background(), ns))
}

func (h *deleteHarness) releaseNamespace() {
	h.t.Helper()

	ns := &corev1.Namespace{}
	require.NoError(h.t, h.c.Get(context.Background(), types.NamespacedName{Name: h.nsName}, ns))
	controllerutil.RemoveFinalizer(ns, "test.know-me.tools/hold")
	require.NoError(h.t, h.c.Update(context.Background(), ns))
}

// events returns the Events recorded about the tenant.
func (h *deleteHarness) events(reason string) []corev1.Event {
	h.t.Helper()

	list := &corev1.EventList{}
	require.NoError(h.t, h.c.List(context.Background(), list, client.InNamespace(DefaultOperatorNamespace)))

	var out []corev1.Event

	for _, e := range list.Items {
		if e.InvolvedObject.Name == h.name && e.Reason == reason {
			out = append(out, e)
		}
	}

	return out
}

func deletingCondition(t *testing.T, tenant *tenancyv1alpha1.Tenant) *metav1.Condition {
	t.Helper()

	cond := meta.FindStatusCondition(tenant.Status.Conditions, tenancyv1alpha1.ConditionDeleting)
	require.NotNil(t, cond, "no Deleting condition: %+v", tenant.Status.Conditions)

	return cond
}

// Spec "Delete requested" / LC-1: delete quiesces at once and holds data.
func TestDeleteQuiescesAndHoldsData(t *testing.T) {
	h := newDeleteHarness(t, newTenant("alpha"))
	requireCondition(t, h.tenant(), tenancyv1alpha1.ConditionReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)

	h.delete()

	res, err := h.reconcile()
	require.NoError(t, err)
	require.Equal(t, testGrace, res.RequeueAfter, "requeued at purgeAfter")

	tenant := h.tenant()
	require.True(t, controllerutil.ContainsFinalizer(tenant, tenancyv1alpha1.DeletionGuardFinalizer))
	requireCondition(t, tenant, tenancyv1alpha1.ConditionDeleting, metav1.ConditionTrue, tenancyv1alpha1.ReasonGracePeriod)

	wantPurge := h.clock.Now().Add(testGrace)
	require.Equal(t, wantPurge.Format(time.RFC3339), tenant.Annotations[tenancyv1alpha1.AnnotationPurgeAfter])
	require.NotNil(t, tenant.Status.PurgeAfter)
	require.True(t, wantPurge.Equal(tenant.Status.PurgeAfter.Time), "status mirrors the annotation")

	for _, cond := range tenant.Status.Conditions {
		require.NotEqual(t, tenancyv1alpha1.ReasonDeletionNotSupported, cond.Reason)
	}

	d := &appsv1.Deployment{}
	require.NoError(t, h.c.Get(context.Background(), types.NamespacedName{Namespace: h.nsName, Name: workload.DeploymentName}, d))
	require.Equal(t, int32(0), *d.Spec.Replicas, "Deployment scaled to 0")

	err = h.c.Get(context.Background(), types.NamespacedName{Namespace: h.nsName, Name: workload.RouteName}, &gatewayv1.HTTPRoute{})
	require.True(t, apierrors.IsNotFound(err), "HTTPRoute removed, got %v", err)

	require.True(t, h.namespaceExists())

	for _, name := range []string{DatabaseSecretName, AdminKeySecretName} {
		require.NoError(t, h.c.Get(context.Background(), types.NamespacedName{Namespace: h.nsName, Name: name}, &corev1.Secret{}),
			"Secret %s kept during the grace period", name)
	}

	require.NoError(t, h.c.Get(context.Background(), types.NamespacedName{Namespace: h.nsName, Name: workload.PVCName},
		&corev1.PersistentVolumeClaim{}), "PVC kept during the grace period")
	require.Empty(t, h.fp.Drops(), "database kept during the grace period")
	require.True(t, h.allocated(), "prefixes kept during the grace period")
	require.Zero(t, h.rel.Releases())

	// Tenant routing "Route removed at deletion start": a later reconcile
	// in the grace period never recreates the route.
	h.clock.Advance(testGrace / 2)
	_, err = h.reconcile()
	require.NoError(t, err)

	err = h.c.Get(context.Background(), types.NamespacedName{Namespace: h.nsName, Name: workload.RouteName}, &gatewayv1.HTTPRoute{})
	require.True(t, apierrors.IsNotFound(err), "route not recreated while deleting")
}

// purgeAfter is written once and survives a restart: a new reconciler
// instance reads it, and a shorter --deletion-grace-period after the
// restart does not shorten it (threat model L5: the clock is never below
// what was recorded).
func TestDeletePurgeAfterSetOnceAcrossRestart(t *testing.T) {
	h := newDeleteHarness(t, newTenant("alpha"))
	h.delete()

	_, err := h.reconcile()
	require.NoError(t, err)

	recorded := h.tenant().Annotations[tenancyv1alpha1.AnnotationPurgeAfter]

	h.clock.Advance(10 * time.Minute)

	restarted := newReconciler(t, h.c)
	restarted.NewProvisioner = h.fp.factory
	restarted.Clock = h.clock.Now
	restarted.Lifecycle = LifecycleConfig{DeletionGracePeriod: testGrace / 3} // a shorter flag must not shorten it
	restarted.Releaser = h.rel

	res, err := reconcileTenant(t, restarted, h.name)
	require.NoError(t, err)
	require.Equal(t, testGrace-10*time.Minute, res.RequeueAfter)
	require.Equal(t, recorded, h.tenant().Annotations[tenancyv1alpha1.AnnotationPurgeAfter], "never recomputed")
	require.Empty(t, h.fp.Drops())
}

// LC-2: after purgeAfter everything is released in order and the finalizer
// is removed. The order invariant (decision 2) is checked at the moment of
// release: the database was dropped and the namespace is gone.
func TestDeletePurgeAfterGraceReleasesEverything(t *testing.T) {
	h := newDeleteHarness(t, newTenant("alpha"))
	h.rel.beforeRelease = func() {
		// Each purge pass re-runs the idempotent drop from the top, so
		// the count is at least one, not exactly one.
		require.NotEmpty(t, h.fp.Drops(), "database dropped before release")
		require.False(t, h.namespaceExists(), "namespace gone before release")
	}

	h.delete()

	_, err := h.reconcile()
	require.NoError(t, err)

	h.clock.Advance(testGrace)
	h.purgeToCompletion()

	drops := h.fp.Drops()
	require.NotEmpty(t, drops)
	require.Equal(t, "hs_alpha", drops[0].name)
	require.Equal(t, string(testTenantUID("alpha")), drops[0].ownerUID)
	require.False(t, h.namespaceExists())
	require.False(t, h.allocated())
	require.Equal(t, 1, h.rel.Releases(), "exactly one release")
	require.Len(t, h.events(eventReasonPurged), 1)
}

// LC-6 and decision 5: an error on an owned object at any step sets
// Deleting=False/PurgeFailed naming the step, keeps the finalizer, never
// releases early, and the purge resumes once the fault clears.
func TestDeletePurgeFailureAtEachStep(t *testing.T) {
	boom := errors.New("injected failure")

	tests := []struct {
		name           string
		inject         func(h *deleteHarness)
		clear          func(h *deleteHarness)
		step           string
		wantNamespace  bool
		wantDropCalled bool
	}{
		{
			name:          "drop database",
			inject:        func(h *deleteHarness) { h.fp.setDrop(pgprovision.DropResult{}, boom) },
			clear:         func(h *deleteHarness) { h.fp.setDrop(pgprovision.DropResult{}, nil) },
			step:          "purge step 1",
			wantNamespace: true,
		},
		{
			name:           "capacity lock busy",
			inject:         func(h *deleteHarness) { h.fp.setDrop(pgprovision.DropResult{}, pgprovision.ErrCapacityLockBusy) },
			clear:          func(h *deleteHarness) { h.fp.setDrop(pgprovision.DropResult{}, nil) },
			step:           "purge step 1",
			wantNamespace:  true,
			wantDropCalled: true,
		},
		{
			name:           "delete namespace",
			inject:         func(h *deleteHarness) { h.setNamespaceDeleteErr(boom) },
			clear:          func(h *deleteHarness) { h.setNamespaceDeleteErr(nil) },
			step:           "purge step 2",
			wantNamespace:  true,
			wantDropCalled: true,
		},
		{
			name:           "read allocation",
			inject:         func(h *deleteHarness) { h.rel.set(nil, boom) },
			clear:          func(h *deleteHarness) { h.rel.set(nil, nil) },
			step:           "purge step 3",
			wantDropCalled: true,
		},
		{
			name:           "release prefixes",
			inject:         func(h *deleteHarness) { h.rel.set(boom, nil) },
			clear:          func(h *deleteHarness) { h.rel.set(nil, nil) },
			step:           "purge step 3",
			wantDropCalled: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newDeleteHarness(t, newTenant("alpha"))
			h.delete()

			_, err := h.reconcile()
			require.NoError(t, err)

			h.clock.Advance(testGrace)
			tt.inject(h)

			if tt.step == "purge step 3" {
				// Step 3 runs only once step 2 has seen the namespace gone:
				// the first pass requests its deletion and requeues.
				_, err = h.reconcile()
				require.NoError(t, err)
			}

			// Several attempts: the fault holds, and nothing later runs.
			for range 3 {
				_, err = h.reconcile()
				require.Error(t, err)
			}

			tenant := h.tenant()
			cond := deletingCondition(t, tenant)
			require.Equal(t, metav1.ConditionFalse, cond.Status)
			require.Equal(t, tenancyv1alpha1.ReasonPurgeFailed, cond.Reason)
			require.Contains(t, cond.Message, tt.step)
			require.True(t, controllerutil.ContainsFinalizer(tenant, tenancyv1alpha1.DeletionGuardFinalizer), "finalizer kept")
			require.True(t, h.allocated(), "prefixes not released")
			require.Zero(t, h.rel.Releases())
			require.Equal(t, tt.wantNamespace, h.namespaceExists())

			if tt.wantDropCalled {
				require.NotEmpty(t, h.fp.Drops())
			}

			tt.clear(h)
			h.purgeToCompletion()
			require.False(t, h.allocated())
			require.Equal(t, 1, h.rel.Releases())
		})
	}
}

// Decision 2: the purge waits until the namespace is gone (not merely
// Terminating) before releasing prefixes, reporting Purging.
func TestDeleteWaitsForTerminatingNamespace(t *testing.T) {
	h := newDeleteHarness(t, newTenant("alpha"))
	h.holdNamespace()
	h.delete()

	_, err := h.reconcile()
	require.NoError(t, err)

	h.clock.Advance(testGrace)

	for range 3 {
		res, err := h.reconcile()
		require.NoError(t, err)
		require.Equal(t, namespaceBusyRequeue, res.RequeueAfter)
	}

	cond := deletingCondition(t, h.tenant())
	require.Equal(t, metav1.ConditionTrue, cond.Status)
	require.Equal(t, tenancyv1alpha1.ReasonPurging, cond.Reason)
	require.Contains(t, cond.Message, "waiting for namespace tenant-alpha")
	require.True(t, h.allocated(), "no release while the namespace is Terminating")
	require.Zero(t, h.rel.Releases())

	h.releaseNamespace()
	h.purgeToCompletion()
	require.False(t, h.allocated())
}

// Decision 3: a database and role not stamped for this Tenant are skipped,
// recorded in an Event and the Deleting message, and the purge proceeds.
func TestDeleteNotOwnedDatabaseIsSkipped(t *testing.T) {
	h := newDeleteHarness(t, newTenant("alpha"))
	h.fp.setDrop(pgprovision.DropResult{DatabaseSkippedNotOwned: true, RoleSkippedNotOwned: true}, nil)
	h.holdNamespace()
	h.delete()

	_, err := h.reconcile()
	require.NoError(t, err)

	h.clock.Advance(testGrace)

	for range 2 {
		_, err = h.reconcile()
		require.NoError(t, err)
	}

	cond := deletingCondition(t, h.tenant())
	require.Equal(t, tenancyv1alpha1.ReasonPurging, cond.Reason)
	require.Contains(t, cond.Message, "skipped: not owned: database hs_alpha left in place")
	require.Contains(t, cond.Message, "skipped: not owned: role hs_alpha left in place")

	skips := h.events(eventReasonSkippedNotOwned)
	require.Len(t, skips, 2, "one event per skipped object, not repeated while the condition carries it")
	require.True(t, strings.HasPrefix(skips[0].Message, skippedNotOwned))

	h.releaseNamespace()
	h.purgeToCompletion()
	require.False(t, h.allocated())
}

// A namespace the Tenant never adopted (NamespaceConflict) is left in
// place: the purge skips it as not owned and still completes.
func TestDeleteForeignNamespaceIsNotDeleted(t *testing.T) {
	squatter := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "tenant-alpha", Labels: map[string]string{"owner": "someone-else"}}}
	h := newDeleteHarness(t, newTenant("alpha"), squatter)
	requireCondition(t, h.tenant(), tenancyv1alpha1.ConditionNamespaceReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonNamespaceConflict)

	h.delete()

	_, err := h.reconcile()
	require.NoError(t, err)

	h.clock.Advance(testGrace)
	h.purgeToCompletion()

	ns := &corev1.Namespace{}
	require.NoError(t, h.c.Get(context.Background(), types.NamespacedName{Name: "tenant-alpha"}, ns))
	require.True(t, ns.DeletionTimestamp.IsZero(), "foreign namespace untouched")
	require.Len(t, h.events(eventReasonSkippedNotOwned), 1)
}

// Security review R-01: a database dropped although it carried another
// Tenant's stamp (forged by the tenant role that owns it) is recorded in a
// DatabaseStampForged Warning event, not DatabaseStampMissing, and the
// purge completes.
func TestDeleteForgedDatabaseStampRecorded(t *testing.T) {
	h := newDeleteHarness(t, newTenant("alpha"))
	h.fp.setDrop(pgprovision.DropResult{
		DatabaseDropped: true, RoleDropped: true, DatabaseAttributedByRole: true, DatabaseStampForged: true,
	}, nil)
	h.delete()

	_, err := h.reconcile()
	require.NoError(t, err)

	h.clock.Advance(testGrace)
	h.purgeToCompletion()

	forged := h.events(eventReasonDatabaseStampForged)
	require.NotEmpty(t, forged)
	require.Equal(t, corev1.EventTypeWarning, forged[0].Type)
	require.Contains(t, forged[0].Message, "hs_alpha")
	require.Empty(t, h.events(eventReasonDatabaseStampMissing), "a forged stamp is reported as forged")
}

// Security review R-02: a Drop that fails on a grant in another database
// sets PurgeFailed with a message naming the blocking database; a database
// Drop reopened is recorded in a Warning event even when Drop then failed.
func TestDeleteBlockingDatabaseNamedInPurgeFailed(t *testing.T) {
	h := newDeleteHarness(t, newTenant("alpha"))
	h.fp.setDrop(pgprovision.DropResult{
		DatabaseDropped:   true,
		ReopenedDatabases: []pgprovision.ReopenedDatabase{{Name: "hs_bravo", Restored: true}},
	},
		errors.New(`drop role hs_alpha: revoke role privileges in database "hs_bravo": permission denied`))
	h.delete()

	_, err := h.reconcile()
	require.NoError(t, err)

	h.clock.Advance(testGrace)

	_, err = h.reconcile()
	require.Error(t, err)

	cond := deletingCondition(t, h.tenant())
	require.Equal(t, tenancyv1alpha1.ReasonPurgeFailed, cond.Reason)
	require.Contains(t, cond.Message, "purge step 1 (drop database")
	require.Contains(t, cond.Message, `"hs_bravo"`)
	require.True(t, h.namespaceExists())
	require.True(t, h.allocated())

	reopened := h.events(eventReasonDependentDatabaseReopened)
	require.NotEmpty(t, reopened)
	require.Equal(t, corev1.EventTypeWarning, reopened[0].Type)
	require.Contains(t, reopened[0].Message, "hs_bravo")
	require.Contains(t, reopened[0].Message, "set to refuse connections again")
	require.Empty(t, h.events(eventReasonDependentDatabaseLeftOpen))
}

// Security review RR-03: a database Drop opened but could not close again
// is recorded in a DependentDatabaseLeftOpen Warning naming the database
// and the manual ALTER DATABASE ... ALLOW_CONNECTIONS false, never in a
// DependentDatabaseReopened event claiming it was closed. A database that
// was closed again in the same Drop keeps its DependentDatabaseReopened
// event.
func TestDeleteDependentDatabaseLeftOpenRecorded(t *testing.T) {
	h := newDeleteHarness(t, newTenant("alpha"))
	h.fp.setDrop(pgprovision.DropResult{
		DatabaseDropped: true,
		ReopenedDatabases: []pgprovision.ReopenedDatabase{
			{Name: "hs_bravo", Restored: true},
			{Name: "hs_delta", Restored: false},
		},
	}, errors.New(`drop role hs_alpha: restore ALLOW_CONNECTIONS false on database "hs_delta": connection reset`))
	h.delete()

	_, err := h.reconcile()
	require.NoError(t, err)

	h.clock.Advance(testGrace)

	_, err = h.reconcile()
	require.Error(t, err)

	leftOpen := h.events(eventReasonDependentDatabaseLeftOpen)
	require.Len(t, leftOpen, 1)
	require.Equal(t, corev1.EventTypeWarning, leftOpen[0].Type)
	require.Contains(t, leftOpen[0].Message, "hs_delta")
	require.Contains(t, leftOpen[0].Message, `ALTER DATABASE "hs_delta" ALLOW_CONNECTIONS false`)
	require.NotContains(t, leftOpen[0].Message, "set to refuse connections again")

	reopened := h.events(eventReasonDependentDatabaseReopened)
	require.Len(t, reopened, 1)
	require.Contains(t, reopened[0].Message, "hs_bravo")
	require.NotContains(t, reopened[0].Message, "hs_delta")

	cond := deletingCondition(t, h.tenant())
	require.Equal(t, tenancyv1alpha1.ReasonPurgeFailed, cond.Reason)
	require.Contains(t, cond.Message, `"hs_delta"`)
}

func TestQuoteIdentifier(t *testing.T) {
	require.Equal(t, `"hs_bravo"`, quoteIdentifier("hs_bravo"))
	require.Equal(t, `"we""ird"`, quoteIdentifier(`we"ird`))
}

// Threat model L5: an unparseable purge-after annotation, whether it
// predates the deletion or was written during the grace period, is
// ignored and overwritten. It never holds the purge and never shortens the
// grace period.
func TestDeleteInvalidPurgeAfterIsOverwritten(t *testing.T) {
	t.Run("before deletion", func(t *testing.T) {
		h := newDeleteHarness(t, newTenant("alpha"))

		tenant := h.tenant()
		tenant.Annotations = map[string]string{tenancyv1alpha1.AnnotationPurgeAfter: "soon"}
		require.NoError(t, h.c.Update(context.Background(), tenant))
		h.delete()

		res, err := h.reconcile()
		require.NoError(t, err)
		require.Equal(t, testGrace, res.RequeueAfter)
		requireCondition(t, h.tenant(), tenancyv1alpha1.ConditionDeleting, metav1.ConditionTrue, tenancyv1alpha1.ReasonGracePeriod)
		require.Equal(t, h.clock.Now().Add(testGrace).Format(time.RFC3339), h.tenant().Annotations[tenancyv1alpha1.AnnotationPurgeAfter])
	})

	t.Run("during grace", func(t *testing.T) {
		h := newDeleteHarness(t, newTenant("alpha"))
		h.delete()

		_, err := h.reconcile()
		require.NoError(t, err)

		recorded := h.tenant().Annotations[tenancyv1alpha1.AnnotationPurgeAfter]
		setPurgeAfterAnnotation(t, h, "soon")
		h.clock.Advance(testGrace / 2)

		res, err := h.reconcile()
		require.NoError(t, err)
		require.Equal(t, testGrace/2, res.RequeueAfter)
		require.Equal(t, recorded, h.tenant().Annotations[tenancyv1alpha1.AnnotationPurgeAfter], "restored")
		require.Empty(t, h.fp.Drops())
	})
}

// Decision 11: once deleting, spec.suspend is ignored; the delete flow owns
// the Tenant.
func TestDeleteIgnoresSuspend(t *testing.T) {
	h := newDeleteHarness(t, newTenant("alpha"))

	tenant := h.tenant()
	tenant.Spec.Suspend = true
	require.NoError(t, h.c.Update(context.Background(), tenant))
	h.delete()

	_, err := h.reconcile()
	require.NoError(t, err)
	requireCondition(t, h.tenant(), tenancyv1alpha1.ConditionDeleting, metav1.ConditionTrue, tenancyv1alpha1.ReasonGracePeriod)

	h.clock.Advance(testGrace)
	h.purgeToCompletion()
}

// A Tenant without the finalizer (already purged, or removed by hand) is
// left alone.
func TestDeleteWithoutFinalizerIsNoop(t *testing.T) {
	now := metav1.NewTime(time.Now())
	tenant := newTenant("alpha")
	tenant.Finalizers = []string{"other.example.com/hold"}
	tenant.DeletionTimestamp = &now

	c := newFakeClient(t, tenant)
	r := newReconciler(t, c)

	res, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)
	require.Zero(t, res)
	require.Empty(t, getTenant(t, c, "alpha").Annotations[tenancyv1alpha1.AnnotationPurgeAfter])
}

// Final-review finding: a purge that finishes in one pass (the namespace is
// not owned, so there is nothing to wait for) still writes the Deleting
// condition with its "skipped: not owned" notes before the finalizer goes.
func TestDeleteOnePassPurgeRecordsSkipsInCondition(t *testing.T) {
	squatter := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "tenant-alpha", Labels: map[string]string{"owner": "someone-else"}}}
	h := newDeleteHarness(t, newTenant("alpha"), squatter)
	h.fp.setDrop(pgprovision.DropResult{DatabaseSkippedNotOwned: true, RoleSkippedNotOwned: true}, nil)
	h.delete()

	_, err := h.reconcile()
	require.NoError(t, err)

	h.clock.Advance(testGrace)

	_, err = h.reconcile()
	require.NoError(t, err)
	require.True(t, h.tenantGone(), "the purge completes in one pass")

	h.mu.Lock()
	patches := h.statusPatches
	h.mu.Unlock()

	require.NotEmpty(t, patches)
	last := meta.FindStatusCondition(patches[len(patches)-1].Conditions, tenancyv1alpha1.ConditionDeleting)
	require.NotNil(t, last)
	require.Equal(t, tenancyv1alpha1.ReasonPurging, last.Reason)
	require.Contains(t, last.Message, "skipped: not owned: database hs_alpha left in place")
	require.Contains(t, last.Message, "skipped: not owned: role hs_alpha left in place")
	require.Contains(t, last.Message, "removing the finalizer")
}
