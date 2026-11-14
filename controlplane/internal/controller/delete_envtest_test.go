package controller

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/ipam"
	"github.com/juanfont/headscale/controlplane/internal/pgprovision"
	"github.com/juanfont/headscale/controlplane/internal/workload"
)

// The deletion lifecycle (release-tenant-resources 3.3) on the security
// suite's API server: the shipped RBAC and admission policies are
// installed, the reconciler runs as the operator ServiceAccount, and no
// manager runs, so each test drives its own reconcilers with a fake clock.
// envtest has no namespace controller: a deleted namespace stays
// Terminating until finalizeNamespace stands in for it.

// finalizeNamespace completes a Terminating namespace as the namespace
// controller would, through the finalize subresource (as admin).
func finalizeNamespace(t *testing.T, s *securitySuite, name string) {
	t.Helper()

	cs, err := kubernetes.NewForConfig(s.env.Config)
	require.NoError(t, err)

	ctx := context.Background()

	ns, err := cs.CoreV1().Namespaces().Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return
	}

	require.NoError(t, err)

	if ns.DeletionTimestamp.IsZero() {
		return
	}

	ns.Spec.Finalizers = nil
	_, err = cs.CoreV1().Namespaces().Finalize(ctx, ns, metav1.UpdateOptions{})
	if apierrors.IsNotFound(err) {
		return
	}

	require.NoError(t, err)

	// As the namespace controller does: once finalized, delete again and
	// the API server removes it.
	err = cs.CoreV1().Namespaces().Delete(ctx, name, metav1.DeleteOptions{})
	if !apierrors.IsNotFound(err) {
		require.NoError(t, err)
	}
}

func tenantExists(t *testing.T, c client.Client, name string) bool {
	t.Helper()

	err := c.Get(context.Background(), types.NamespacedName{Name: name}, &tenancyv1alpha1.Tenant{})
	if apierrors.IsNotFound(err) {
		return false
	}

	require.NoError(t, err)

	return true
}

// drivePurge reconciles until the Tenant is gone, finalizing its namespace
// whenever it is Terminating. The grace clock never ends before
// deletionTimestamp + grace (threat model L5), and the API server stamps
// deletionTimestamp from the real clock, which may be ahead of a test
// clock read earlier; r's clock is therefore moved up to that floor.
func drivePurge(t *testing.T, s *securitySuite, r *TenantReconciler, name string) {
	t.Helper()

	liftClockToGraceFloor(t, s, r, name)

	deadline := time.Now().Add(2 * envTimeout)

	for tenantExists(t, s.admin, name) {
		_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: name}})

		finalizeNamespace(t, s, "tenant-"+name)

		require.True(t, time.Now().Before(deadline), "tenant %s not purged (last error %v)", name, err)
		time.Sleep(envTick)
	}
}

// liftClockToGraceFloor makes r's clock read at least the Tenant's
// deletionTimestamp + grace.
func liftClockToGraceFloor(t *testing.T, s *securitySuite, r *TenantReconciler, name string) {
	t.Helper()

	tenant := &tenancyv1alpha1.Tenant{}

	err := s.admin.Get(context.Background(), types.NamespacedName{Name: name}, tenant)
	if apierrors.IsNotFound(err) || (err == nil && tenant.DeletionTimestamp == nil) {
		return
	}

	require.NoError(t, err)

	floor := tenant.DeletionTimestamp.Add(r.deletionGracePeriod())
	clock := r.Clock

	if clock == nil {
		clock = time.Now
	}

	r.Clock = func() time.Time { return later(clock(), floor) }
}

// alignClockWithDeletion moves clock up to the Tenant's deletionTimestamp
// (see testClock.AtLeast).
func alignClockWithDeletion(t *testing.T, s *securitySuite, clock *testClock, name string) {
	t.Helper()

	tenant := &tenancyv1alpha1.Tenant{}
	require.NoError(t, s.admin.Get(context.Background(), types.NamespacedName{Name: name}, tenant))
	require.NotNil(t, tenant.DeletionTimestamp)
	clock.AtLeast(tenant.DeletionTimestamp.Time)
}

// reconcileUntilReady drives r until the Tenant is Ready.
func reconcileUntilReady(t *testing.T, s *securitySuite, r *TenantReconciler, name string) *tenancyv1alpha1.Tenant {
	t.Helper()

	tenant := &tenancyv1alpha1.Tenant{}
	deadline := time.Now().Add(2 * envTimeout)

	for {
		res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: name}})
		require.NoError(t, s.admin.Get(context.Background(), types.NamespacedName{Name: name}, tenant))

		if meta.IsStatusConditionTrue(tenant.Status.Conditions, tenancyv1alpha1.ConditionReady) {
			return tenant
		}

		require.True(t, time.Now().Before(deadline), "tenant not Ready (last error %v): %+v", err, tenant.Status.Conditions)
		time.Sleep(min(max(res.RequeueAfter, envTick), time.Second))
	}
}

func quarantineRecords(t *testing.T, alloc *ipam.Allocator, tenant string) []ipam.QuarantineRecord {
	t.Helper()

	all, err := alloc.Quarantined(context.Background())
	require.NoError(t, err)

	var out []ipam.QuarantineRecord

	for _, rec := range all {
		if rec.Tenant == tenant {
			out = append(out, rec)
		}
	}

	return out
}

// operatorPurgeReconciler is a reconciler running as the operator with the
// given clock and provisioner.
func operatorPurgeReconciler(t *testing.T, s *securitySuite, c client.Client, clock *testClock, fp *fakeProvisioner) *TenantReconciler {
	t.Helper()

	alloc, err := ipam.NewAllocator(s.operator, s.operator, envLedgerKey)
	require.NoError(t, err)

	r := &TenantReconciler{
		Client:         c,
		APIReader:      s.operator,
		Allocator:      alloc,
		AdminSecret:    fakeAdminSecretKey,
		NewProvisioner: fp.factory,
		Clock:          clock.Now,
		Lifecycle:      LifecycleConfig{DeletionGracePeriod: testGrace},
	}
	newInstanceFakes(t).wire(r)

	return r
}

// LC-1 and LC-2 as the operator: quiesce, grace expiry on a fake clock, a
// restart (new reconciler instance) at purge time, the namespace delete
// admitted by tenant-namespace-identity, then exactly one quarantine
// record and the finalizer removed.
func TestEnvtest_DeleteLifecycleAsOperator(t *testing.T) {
	s := requireSecuritySuite(t)
	ctx := context.Background()
	name := "purge-op"

	require.NoError(t, s.admin.Create(ctx, newTenant(name)))

	clock := newTestClock()
	fp := &fakeProvisioner{}
	r := operatorPurgeReconciler(t, s, s.operator, clock, fp)
	ready := reconcileUntilReady(t, s, r, name)

	require.NoError(t, s.admin.Delete(ctx, ready))
	alignClockWithDeletion(t, s, clock, name)

	res, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: name}})
	require.NoError(t, err)
	require.Equal(t, testGrace, res.RequeueAfter)

	tenant := &tenancyv1alpha1.Tenant{}
	require.NoError(t, s.admin.Get(ctx, types.NamespacedName{Name: name}, tenant))
	requireCondition(t, tenant, tenancyv1alpha1.ConditionDeleting, metav1.ConditionTrue, tenancyv1alpha1.ReasonGracePeriod)
	require.Equal(t, clock.Now().Add(testGrace).Format(time.RFC3339), tenant.Annotations[tenancyv1alpha1.AnnotationPurgeAfter])

	nsName := "tenant-" + name
	d := &appsv1.Deployment{}
	require.NoError(t, s.admin.Get(ctx, types.NamespacedName{Namespace: nsName, Name: workload.DeploymentName}, d))
	require.Equal(t, int32(0), *d.Spec.Replicas)

	err = s.admin.Get(ctx, types.NamespacedName{Namespace: nsName, Name: workload.RouteName}, &gatewayv1.HTTPRoute{})
	require.True(t, apierrors.IsNotFound(err), "route deleted as the operator, got %v", err)
	require.Empty(t, fp.Drops())

	// Restart at purge time: a fresh reconciler reads the recorded
	// purge-after and purges.
	clock.Advance(testGrace)
	restarted := operatorPurgeReconciler(t, s, s.operator, clock, fp)

	_, err = restarted.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: name}})
	require.NoError(t, err)

	ns := &corev1.Namespace{}
	require.NoError(t, s.admin.Get(ctx, types.NamespacedName{Name: nsName}, ns))
	require.False(t, ns.DeletionTimestamp.IsZero(), "namespace deletion admitted for the operator")

	allocated, err := restarted.Allocator.Allocated(ctx, name)
	require.NoError(t, err)
	require.True(t, allocated, "no release while the namespace is Terminating")

	require.NoError(t, s.admin.Get(ctx, types.NamespacedName{Name: name}, tenant))
	requireCondition(t, tenant, tenancyv1alpha1.ConditionDeleting, metav1.ConditionTrue, tenancyv1alpha1.ReasonPurging)

	drivePurge(t, s, restarted, name)

	allocated, err = restarted.Allocator.Allocated(ctx, name)
	require.NoError(t, err)
	require.False(t, allocated)

	records := quarantineRecords(t, restarted.Allocator, name)
	require.Len(t, records, 1)
	require.Equal(t, ready.Status.IPv4Prefix, records[0].IPv4.String())
	require.Equal(t, ready.Status.IPv6Prefix, records[0].IPv6.String())
	require.False(t, records[0].ReleasedAt.IsZero())
	require.Equal(t, "hs_purge_op", fp.Drops()[0].name)

	events := &corev1.EventList{}
	require.NoError(t, s.admin.List(ctx, events, client.InNamespace(DefaultOperatorNamespace)))
	require.True(t, hasEvent(events, name, eventReasonPurged), "Purged event recorded in the operator namespace")
}

func hasEvent(events *corev1.EventList, tenant, reason string) bool {
	for _, e := range events.Items {
		if e.InvolvedObject.Name == tenant && e.InvolvedObject.Kind == "Tenant" && e.Reason == reason {
			return true
		}
	}

	return false
}

// namespaceDeleteFailer fails namespace deletes while err is set.
type namespaceDeleteFailer struct {
	client.Client

	mu  sync.Mutex
	err error
}

func (c *namespaceDeleteFailer) set(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.err = err
}

func (c *namespaceDeleteFailer) Delete(ctx context.Context, obj client.Object, opts ...client.DeleteOption) error {
	if _, ok := obj.(*corev1.Namespace); ok {
		c.mu.Lock()
		err := c.err
		c.mu.Unlock()

		if err != nil {
			return err
		}
	}

	return c.Client.Delete(ctx, obj, opts...)
}

// deletedTenantFixture creates, as admin, a Tenant held by the finalizer
// with purge-after already set, its prefixes and, when withNamespace, its
// tenant namespace (as the operator, which alone may label it), then
// deletes it and records purge-after in status as a first quiesce would
// have (an annotation without it is ignored, threat model L5). The grace
// clock still never ends before deletionTimestamp + grace: callers move
// their clock past that (drivePurge does).
func deletedTenantFixture(
	t *testing.T,
	s *securitySuite,
	alloc *ipam.Allocator,
	name string,
	purgeAfter time.Time,
	withNamespace bool,
) *tenancyv1alpha1.Tenant {
	t.Helper()

	ctx := context.Background()

	tenant := newTenant(name)
	tenant.Finalizers = []string{tenancyv1alpha1.DeletionGuardFinalizer}
	tenant.Annotations = map[string]string{tenancyv1alpha1.AnnotationPurgeAfter: purgeAfter.UTC().Format(time.RFC3339)}
	require.NoError(t, s.admin.Create(ctx, tenant))

	_, err := alloc.Allocate(ctx, ipam.Request{Tenant: name})
	require.NoError(t, err)

	if withNamespace {
		require.NoError(t, s.operator.Create(ctx, tenantNamespace("tenant-"+name, name, string(tenant.UID))))
	}

	require.NoError(t, s.admin.Delete(ctx, tenant))

	require.NoError(t, s.admin.Get(ctx, types.NamespacedName{Name: name}, tenant))

	before := tenant.DeepCopy()
	tenant.Status.PurgeAfter = &metav1.Time{Time: purgeAfter.UTC().Truncate(time.Second)}
	require.NoError(t, s.admin.Status().Patch(ctx, tenant, client.MergeFrom(before)))

	return tenant
}

// LC-6 and decision 5 on a real API server: a failure at each purge step
// sets PurgeFailed, keeps the finalizer and never releases early; once the
// fault clears the purge completes with one quarantine record.
func TestEnvtest_PurgeFailureInjection(t *testing.T) {
	s := requireSecuritySuite(t)
	ctx := context.Background()
	boom := errors.New("injected failure")

	tests := []struct {
		name          string
		inject        func(fp *fakeProvisioner, nc *namespaceDeleteFailer, rel *fakeReleaser)
		step          string
		wantNamespace bool
	}{
		{
			name: "pf-drop",
			inject: func(fp *fakeProvisioner, _ *namespaceDeleteFailer, _ *fakeReleaser) {
				fp.setDrop(pgprovision.DropResult{}, boom)
			},
			step:          "purge step 1",
			wantNamespace: true,
		},
		{
			name:          "pf-ns",
			inject:        func(_ *fakeProvisioner, nc *namespaceDeleteFailer, _ *fakeReleaser) { nc.set(boom) },
			step:          "purge step 2",
			wantNamespace: true,
		},
		{
			name:   "pf-release",
			inject: func(_ *fakeProvisioner, _ *namespaceDeleteFailer, rel *fakeReleaser) { rel.set(boom, nil) },
			step:   "purge step 3",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clock := newTestClock()
			fp := &fakeProvisioner{}
			nc := &namespaceDeleteFailer{Client: s.operator}
			r := operatorPurgeReconciler(t, s, nc, clock, fp)
			rel := &fakeReleaser{inner: r.Allocator}
			r.Releaser = rel

			deletedTenantFixture(t, s, r.Allocator, tt.name, clock.Now(), true)
			liftClockToGraceFloor(t, s, r, tt.name)
			tt.inject(fp, nc, rel)

			// Several attempts. A Terminating namespace is completed so the
			// failure under test is the only thing holding the purge (the
			// release case first waits one reconcile for the namespace).
			var lastErr error

			req := ctrl.Request{NamespacedName: types.NamespacedName{Name: tt.name}}
			for range 4 {
				_, lastErr = r.Reconcile(ctx, req)
				finalizeNamespace(t, s, "tenant-"+tt.name)
			}

			require.Error(t, lastErr)

			tenant := &tenancyv1alpha1.Tenant{}
			require.NoError(t, s.admin.Get(ctx, types.NamespacedName{Name: tt.name}, tenant))
			requireCondition(t, tenant, tenancyv1alpha1.ConditionDeleting, metav1.ConditionFalse, tenancyv1alpha1.ReasonPurgeFailed)
			require.Contains(t, meta.FindStatusCondition(tenant.Status.Conditions, tenancyv1alpha1.ConditionDeleting).Message, tt.step)
			require.True(t, controllerutil.ContainsFinalizer(tenant, tenancyv1alpha1.DeletionGuardFinalizer))

			allocated, err := r.Allocator.Allocated(ctx, tt.name)
			require.NoError(t, err)
			require.True(t, allocated, "prefixes not released")
			require.Empty(t, quarantineRecords(t, r.Allocator, tt.name))

			err = s.admin.Get(ctx, types.NamespacedName{Name: "tenant-" + tt.name}, &corev1.Namespace{})
			require.Equal(t, tt.wantNamespace, err == nil, "namespace present: got err %v", err)

			fp.setDrop(pgprovision.DropResult{}, nil)
			nc.set(nil)
			rel.set(nil, nil)
			drivePurge(t, s, r, tt.name)

			require.Len(t, quarantineRecords(t, r.Allocator, tt.name), 1)
		})
	}
}

// Decision 3 on a real API server: a not-owned database and role are
// skipped, recorded in an Event, and the purge completes.
func TestEnvtest_PurgeSkipsNotOwnedDatabase(t *testing.T) {
	s := requireSecuritySuite(t)
	ctx := context.Background()
	name := "pf-notowned"

	clock := newTestClock()
	fp := &fakeProvisioner{}
	fp.setDrop(pgprovision.DropResult{DatabaseSkippedNotOwned: true, RoleSkippedNotOwned: true}, nil)
	r := operatorPurgeReconciler(t, s, s.operator, clock, fp)

	deletedTenantFixture(t, s, r.Allocator, name, clock.Now(), true)
	drivePurge(t, s, r, name)

	events := &corev1.EventList{}
	require.NoError(t, s.admin.List(ctx, events, client.InNamespace(DefaultOperatorNamespace)))
	require.True(t, hasEvent(events, name, eventReasonSkippedNotOwned))
	require.Len(t, quarantineRecords(t, r.Allocator, name), 1)
}

// barrierReader holds the next n reads of the ledger, after they return,
// until all n have read: n racing releasers all see the same ledger
// version before any of them writes.
type barrierReader struct {
	client.Reader

	key types.NamespacedName

	mu      sync.Mutex
	pending int
	gate    chan struct{}
}

func (b *barrierReader) arm(n int) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.pending = n
	b.gate = make(chan struct{})
}

func (b *barrierReader) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	err := b.Reader.Get(ctx, key, obj, opts...)
	if key != b.key {
		return err
	}

	b.mu.Lock()

	if b.pending == 0 {
		b.mu.Unlock()

		return err
	}

	gate := b.gate
	b.pending--

	if b.pending == 0 {
		close(gate)
	}

	b.mu.Unlock()

	select {
	case <-gate:
	case <-time.After(envTimeout):
	}

	return err
}

// raceReleaser makes two reconcilers enter Release together, after both
// have seen the allocation, and arms the ledger read barrier.
type raceReleaser struct {
	inner  PrefixReleaser
	reader *barrierReader

	mu      sync.Mutex
	arrived int
	ready   chan struct{}
}

func (r *raceReleaser) Allocated(ctx context.Context, tenant string) (bool, error) {
	return r.inner.Allocated(ctx, tenant)
}

func (r *raceReleaser) LedgerExists(ctx context.Context) (bool, error) {
	return r.inner.LedgerExists(ctx)
}

func (r *raceReleaser) Quarantined(ctx context.Context) ([]ipam.QuarantineRecord, error) {
	return r.inner.Quarantined(ctx)
}

func (r *raceReleaser) Release(ctx context.Context, tenant string) error {
	r.mu.Lock()
	r.arrived++

	if r.arrived == 2 {
		r.reader.arm(2)
		close(r.ready)
	}

	r.mu.Unlock()

	select {
	case <-r.ready:
	case <-time.After(envTimeout):
	}

	return r.inner.Release(ctx, tenant)
}

// LC-7 envtest: two reconcilers purge the same deleted Tenant at once
// against one ledger; both see the allocation and both call Release with
// the same ledger version, and exactly one quarantine record results. The
// same race with ipam's release guard disabled (test hook) records a
// duplicate, proving the test detects one.
func TestEnvtest_ConcurrentPurgeReleasesOnce(t *testing.T) {
	s := requireSecuritySuite(t)

	tests := []struct {
		name          string
		guardDisabled bool
		wantRecords   int
	}{
		{name: "race-guarded", wantRecords: 1},
		{name: "race-unguarded", guardDisabled: true, wantRecords: 2},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			ledger := types.NamespacedName{Namespace: DefaultOperatorNamespace, Name: "ledger-" + tt.name}
			reader := &barrierReader{Reader: s.admin, key: ledger}

			var opts []ipam.Option
			if tt.guardDisabled {
				opts = append(opts, ipam.WithReleaseGuardDisabled())
			}

			alloc, err := ipam.NewAllocator(reader, s.admin, ledger, opts...)
			require.NoError(t, err)

			// No tenant namespace: step 2 is already done.
			deletedTenantFixture(t, s, alloc, tt.name, time.Now().Add(-time.Minute), false)

			rel := &raceReleaser{inner: alloc, reader: reader, ready: make(chan struct{})}
			newR := func() *TenantReconciler {
				return &TenantReconciler{
					Client:         s.admin,
					APIReader:      s.admin,
					Allocator:      alloc,
					Releaser:       rel,
					AdminSecret:    fakeAdminSecretKey,
					NewProvisioner: (&fakeProvisioner{}).factory,
					Lifecycle:      LifecycleConfig{DeletionGracePeriod: testGrace},
				}
			}

			var wg sync.WaitGroup
			for range 2 {
				r := newR()
				liftClockToGraceFloor(t, s, r, tt.name)
				wg.Go(func() {
					_, _ = r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: tt.name}})
				})
			}

			wg.Wait()

			require.Len(t, quarantineRecords(t, alloc, tt.name), tt.wantRecords)

			allocated, err := alloc.Allocated(ctx, tt.name)
			require.NoError(t, err)
			require.False(t, allocated)

			drivePurge(t, s, newR(), tt.name)
		})
	}
}

// SEC-9: as the operator, deleting namespace default or an unlabelled
// tenant-fake is refused by tenant-namespace-identity; deleting its own
// labelled tenant namespace is allowed. The policy fails closed and its
// binding covers DELETE. Deletes by others are not constrained here.
func TestNamespaceDeletePolicy(t *testing.T) {
	s := requireSecuritySuite(t)
	ctx := context.Background()

	const want = "may only delete tenant-<name> namespaces"

	t.Run("operator deletes default", func(t *testing.T) {
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "default"}}
		requireDenied(t, s.operator.Delete(ctx, ns, client.DryRunAll), want)
	})

	t.Run("operator deletes unlabelled tenant-fake", func(t *testing.T) {
		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "tenant-fake"}}
		require.NoError(t, s.admin.Create(ctx, ns))
		requireDenied(t, s.operator.Delete(ctx, ns, client.DryRunAll), want)

		require.NoError(t, s.admin.Delete(ctx, ns, client.DryRunAll), "deletes by others are not constrained")
	})

	t.Run("operator deletes its labelled tenant namespace", func(t *testing.T) {
		ns := tenantNamespace("tenant-sec9", "sec9", string(testTenantUID("sec9")))
		require.NoError(t, s.operator.Create(ctx, ns))
		require.NoError(t, s.operator.Delete(ctx, ns, client.DryRunAll))

		got := &corev1.Namespace{}
		require.NoError(t, s.admin.Get(ctx, types.NamespacedName{Name: "tenant-sec9"}, got))
		require.True(t, got.DeletionTimestamp.IsZero(), "dry run only")
	})

	t.Run("policy fails closed and its binding covers DELETE", func(t *testing.T) {
		policy := &unstructured.Unstructured{}
		policy.SetAPIVersion("admissionregistration.k8s.io/v1")
		policy.SetKind("ValidatingAdmissionPolicy")
		require.NoError(t, s.admin.Get(ctx, types.NamespacedName{Name: "tenant-namespace-identity"}, policy))

		failure, _, err := unstructured.NestedString(policy.Object, "spec", "failurePolicy")
		require.NoError(t, err)
		require.Equal(t, "Fail", failure)

		rules, _, err := unstructured.NestedSlice(policy.Object, "spec", "matchConstraints", "resourceRules")
		require.NoError(t, err)
		require.Len(t, rules, 1)

		ops, _, err := unstructured.NestedStringSlice(rules[0].(map[string]any), "operations")
		require.NoError(t, err)
		require.Contains(t, ops, "DELETE")

		binding := &unstructured.Unstructured{}
		binding.SetAPIVersion("admissionregistration.k8s.io/v1")
		binding.SetKind("ValidatingAdmissionPolicyBinding")
		require.NoError(t, s.admin.Get(ctx, types.NamespacedName{Name: "tenant-namespace-identity"}, binding))

		_, narrowed, err := unstructured.NestedMap(binding.Object, "spec", "matchResources")
		require.NoError(t, err)
		require.False(t, narrowed, "the binding must not narrow the operations it covers")
	})
}

// SEC-9 extended (threat model L2), on the shipped policy and RBAC: the
// operator reads the namespace identity policy and binding with its own
// credentials, and while the binding is absent it holds the purge before
// step 1 (PurgeFailed, security review R-04) instead of dropping the
// database and deleting the namespace; once the binding is restored the
// purge completes. The shipped policy also passes the R-03 shape checks
// (rule 5 and its variables as written in the YAML).
func TestEnvtest_PurgeHeldWithoutNamespaceGuardBinding(t *testing.T) {
	s := requireSecuritySuite(t)
	ctx := context.Background()
	name := "pf-guard"

	clock := newTestClock()
	fp := &fakeProvisioner{}
	r := operatorPurgeReconciler(t, s, s.operator, clock, fp)

	require.NoError(t, r.checkNamespaceDeleteGuard(ctx), "the shipped policy and binding satisfy the guard, read as the operator")

	deletedTenantFixture(t, s, r.Allocator, name, clock.Now(), true)
	liftClockToGraceFloor(t, s, r, name)

	binding := &admissionregistrationv1.ValidatingAdmissionPolicyBinding{}
	require.NoError(t, s.admin.Get(ctx, types.NamespacedName{Name: NamespaceIdentityPolicy}, binding))

	saved := binding.DeepCopy()
	saved.ResourceVersion, saved.UID, saved.CreationTimestamp, saved.ManagedFields = "", "", metav1.Time{}, nil

	restored := false
	restore := func() {
		if restored {
			return
		}

		restored = true

		require.NoError(t, s.admin.Create(ctx, saved.DeepCopy()))
		require.NoError(t, waitForNamespacePolicy(ctx, s.admin))
	}

	require.NoError(t, s.admin.Delete(ctx, binding))
	t.Cleanup(restore)

	req := ctrl.Request{NamespacedName: types.NamespacedName{Name: name}}

	var lastErr error
	for range 3 {
		_, lastErr = r.Reconcile(ctx, req)
	}

	require.ErrorIs(t, lastErr, errNamespaceGuardNotEnforced)

	tenant := &tenancyv1alpha1.Tenant{}
	require.NoError(t, s.admin.Get(ctx, types.NamespacedName{Name: name}, tenant))
	requireCondition(t, tenant, tenancyv1alpha1.ConditionDeleting, metav1.ConditionFalse, tenancyv1alpha1.ReasonPurgeFailed)
	require.Contains(t, meta.FindStatusCondition(tenant.Status.Conditions, tenancyv1alpha1.ConditionDeleting).Message,
		"ValidatingAdmissionPolicyBinding tenant-namespace-identity not found")

	ns := &corev1.Namespace{}
	require.NoError(t, s.admin.Get(ctx, types.NamespacedName{Name: "tenant-" + name}, ns))
	require.True(t, ns.DeletionTimestamp.IsZero(), "no namespace delete without the binding")
	require.Empty(t, fp.Drops(), "the database is not dropped without the binding (R-04)")

	allocated, err := r.Allocator.Allocated(ctx, name)
	require.NoError(t, err)
	require.True(t, allocated, "no release")

	restore()
	drivePurge(t, s, r, name)
	require.Len(t, quarantineRecords(t, r.Allocator, name), 1)
}
