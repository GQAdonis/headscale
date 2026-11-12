package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/netip"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/ipam"
	"github.com/juanfont/headscale/controlplane/internal/testenv"
)

// These tests drive Reconcile directly against the controller-runtime fake
// client. They cover branches that are awkward to reach on a live API
// server (pool exhaustion, names that bypassed admission). The envtest
// suite covers the same behaviour end to end.

var fakeLedgerKey = types.NamespacedName{Namespace: "controlplane-system", Name: "tenant-address-ledger"}

func twoSlotPool() ipam.Pool {
	return ipam.Pool{
		IPv4: ipam.Family{Prefix: netip.MustParsePrefix("100.64.0.0/21"), SlotBits: 22},
		IPv6: ipam.Family{Prefix: netip.MustParsePrefix("fd7a:115c:a1e0::/63"), SlotBits: 64},
	}
}

// newFakeClient returns a fake client holding objs plus a valid Postgres
// admin Secret (see adminSecretFixture).
func newFakeClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()

	return newFakeClientWithoutAdminSecret(t, append([]client.Object{adminSecretFixture()}, objs...)...)
}

func newFakeClientWithoutAdminSecret(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()

	scheme, err := testenv.Scheme()
	require.NoError(t, err)

	return fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&tenancyv1alpha1.Tenant{}).
		WithObjects(objs...).
		WithInterceptorFuncs(kubeletInterceptor()).
		Build()
}

// newReconciler returns a reconciler whose instance stages talk to fresh
// fakes (fake exec, fake /api/v1). Use newInstanceFakes and wire to share
// fakes between reconcilers.
func newReconciler(t *testing.T, c client.Client, opts ...ipam.Option) *TenantReconciler {
	t.Helper()

	r := newBareReconciler(t, c, opts...)
	newInstanceFakes(t).wire(r)

	return r
}

func newBareReconciler(t *testing.T, c client.Client, opts ...ipam.Option) *TenantReconciler {
	t.Helper()

	opts = append([]ipam.Option{ipam.WithBackoff(wait.Backoff{Steps: 5, Duration: time.Millisecond})}, opts...)
	alloc, err := ipam.NewAllocator(c, c, fakeLedgerKey, opts...)
	require.NoError(t, err)

	return &TenantReconciler{
		Client:         c,
		APIReader:      c,
		Allocator:      alloc,
		AdminSecret:    fakeAdminSecretKey,
		NewProvisioner: (&fakeProvisioner{}).factory,
	}
}

// newTenant returns a Tenant with a stable UID: the fake client, unlike an
// API server, assigns none, and the namespace and database stages bind to
// it.
func newTenant(name string) *tenancyv1alpha1.Tenant {
	return &tenancyv1alpha1.Tenant{ObjectMeta: metav1.ObjectMeta{Name: name, UID: testTenantUID(name)}}
}

// testTenantUID derives a well-formed UID from a tenant name.
func testTenantUID(name string) types.UID {
	sum := sha256.Sum256([]byte(name))
	h := hex.EncodeToString(sum[:16])

	return types.UID(h[0:8] + "-" + h[8:12] + "-4" + h[13:16] + "-8" + h[17:20] + "-" + h[20:32])
}

func reconcileTenant(t *testing.T, r *TenantReconciler, name string) (ctrl.Result, error) {
	t.Helper()

	return r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: name}})
}

func getTenant(t *testing.T, c client.Client, name string) *tenancyv1alpha1.Tenant {
	t.Helper()

	tenant := &tenancyv1alpha1.Tenant{}
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Name: name}, tenant))

	return tenant
}

func requireCondition(t *testing.T, tenant *tenancyv1alpha1.Tenant, condType string, status metav1.ConditionStatus, reason string) {
	t.Helper()

	cond := meta.FindStatusCondition(tenant.Status.Conditions, condType)
	require.NotNil(t, cond, "condition %s missing; have %+v", condType, tenant.Status.Conditions)
	require.Equal(t, status, cond.Status, "condition %s: %s", condType, cond.Message)
	require.Equal(t, reason, cond.Reason, "condition %s: %s", condType, cond.Message)
}

func TestReconcileProvisionsTenant(t *testing.T) {
	c := newFakeClient(t, newTenant("team-a"))
	r := newReconciler(t, c)

	res, err := reconcileTenant(t, r, "team-a")
	require.NoError(t, err)
	require.Zero(t, res.RequeueAfter)

	tenant := getTenant(t, c, "team-a")
	require.True(t, controllerutil.ContainsFinalizer(tenant, tenancyv1alpha1.DeletionGuardFinalizer))
	require.Equal(t, PreAuthKeySecretName, tenant.Status.PreAuthKeySecret)
	require.Equal(t, AdminKeySecretName, tenant.Status.AdminKeySecret)
	require.Equal(t, "tenant-team-a", tenant.Status.Namespace)
	require.Equal(t, "hs_team_a", tenant.Status.DatabaseName)
	require.Equal(t, "team-a.know-me.tools", tenant.Status.Hostname)
	require.Equal(t, "team-a.ts.know-me.tools", tenant.Status.MagicDNSBaseDomain)
	require.Equal(t, "100.64.0.0/22", tenant.Status.IPv4Prefix)
	require.Equal(t, "fd7a:115c:a1e0:1::/64", tenant.Status.IPv6Prefix)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionNamespaceReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionAddressesAllocated, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionDatabaseReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)

	ns := &corev1.Namespace{}
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Name: "tenant-team-a"}, ns))
	require.Equal(t, "team-a", ns.Labels[tenancyv1alpha1.LabelTenant])
	require.Equal(t, tenancyv1alpha1.ManagedByValue, ns.Labels[tenancyv1alpha1.LabelManagedBy])
	require.Equal(t, "restricted", ns.Labels["pod-security.kubernetes.io/enforce"])
	require.Empty(t, ns.OwnerReferences, "tenant resources must not be garbage-collectable")

	np := &networkingv1.NetworkPolicy{}
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Namespace: "tenant-team-a", Name: DefaultDenyPolicyName}, np))
	require.Empty(t, np.Spec.PodSelector.MatchLabels)
	require.ElementsMatch(t, []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress}, np.Spec.PolicyTypes)
	require.Empty(t, np.Spec.Ingress)
	require.Empty(t, np.Spec.Egress)

	// A second reconcile is a no-op.
	before := getTenant(t, c, "team-a")
	_, err = reconcileTenant(t, r, "team-a")
	require.NoError(t, err)
	require.Equal(t, before.ResourceVersion, getTenant(t, c, "team-a").ResourceVersion, "converged tenant must not be rewritten")
}

func TestPoolExhaustionKeepsTenantNotReady(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"), newTenant("bravo"), newTenant("charlie"))
	r := newReconciler(t, c, ipam.WithPool(twoSlotPool()))

	for _, name := range []string{"alpha", "bravo"} {
		_, err := reconcileTenant(t, r, name)
		require.NoError(t, err)
	}

	res, err := reconcileTenant(t, r, "charlie")
	require.NoError(t, err, "exhaustion is a condition, not a retryable error")
	require.Positive(t, res.RequeueAfter)

	charlie := getTenant(t, c, "charlie")
	require.Empty(t, charlie.Status.IPv4Prefix)
	require.Empty(t, charlie.Status.IPv6Prefix)
	requireCondition(t, charlie, tenancyv1alpha1.ConditionAddressesAllocated, metav1.ConditionFalse, tenancyv1alpha1.ReasonPoolExhausted)
	requireCondition(t, charlie, tenancyv1alpha1.ConditionReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonStageFailed)
	require.Contains(t, meta.FindStatusCondition(charlie.Status.Conditions, tenancyv1alpha1.ConditionReady).Message,
		tenancyv1alpha1.ReasonPoolExhausted)

	allocs := map[string]ipam.Allocation{}
	for _, name := range []string{"alpha", "bravo"} {
		allocs[name] = statusAllocation(getTenant(t, c, name))
	}

	require.NoError(t, ipam.CheckDisjoint(allocs))
}

func TestRestartKeepsPrefixes(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"), newTenant("bravo"))
	first := newReconciler(t, c)

	for _, name := range []string{"alpha", "bravo"} {
		_, err := reconcileTenant(t, first, name)
		require.NoError(t, err)
	}

	alpha := getTenant(t, c, "alpha")

	// A new reconciler and allocator share nothing in memory with the first.
	restarted := newReconciler(t, c)
	_, err := reconcileTenant(t, restarted, "alpha")
	require.NoError(t, err)

	after := getTenant(t, c, "alpha")
	require.Equal(t, alpha.Status.IPv4Prefix, after.Status.IPv4Prefix)
	require.Equal(t, alpha.Status.IPv6Prefix, after.Status.IPv6Prefix)
}

func TestLedgerLossKeepsStatusPrefixes(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"), newTenant("bravo"))
	r := newReconciler(t, c)

	for _, name := range []string{"alpha", "bravo"} {
		_, err := reconcileTenant(t, r, name)
		require.NoError(t, err)
	}

	alpha := getTenant(t, c, "alpha")
	bravo := getTenant(t, c, "bravo")

	ledger := &corev1.ConfigMap{}
	require.NoError(t, c.Get(context.Background(), fakeLedgerKey, ledger))
	require.NoError(t, c.Delete(context.Background(), ledger))

	// Reconcile bravo first: alpha's status prefixes must not be handed to it.
	for _, name := range []string{"bravo", "alpha"} {
		_, err := reconcileTenant(t, r, name)
		require.NoError(t, err)
	}

	require.Equal(t, bravo.Status.IPv4Prefix, getTenant(t, c, "bravo").Status.IPv4Prefix)
	require.Equal(t, alpha.Status.IPv4Prefix, getTenant(t, c, "alpha").Status.IPv4Prefix)
	require.Equal(t, alpha.Status.IPv6Prefix, getTenant(t, c, "alpha").Status.IPv6Prefix)
}

func TestDeletionIsBlocked(t *testing.T) {
	now := metav1.NewTime(time.Now())
	tenant := newTenant("alpha")
	tenant.Finalizers = []string{tenancyv1alpha1.DeletionGuardFinalizer}
	tenant.DeletionTimestamp = &now

	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "tenant-alpha", Labels: namespaceLabels("alpha")}}
	c := newFakeClient(t, tenant, ns)
	r := newReconciler(t, c)

	res, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)
	require.Zero(t, res.RequeueAfter)

	got := getTenant(t, c, "alpha")
	require.True(t, controllerutil.ContainsFinalizer(got, tenancyv1alpha1.DeletionGuardFinalizer), "finalizer must stay")
	requireCondition(t, got, tenancyv1alpha1.ConditionDeleting, metav1.ConditionFalse, tenancyv1alpha1.ReasonDeletionNotSupported)

	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Name: "tenant-alpha"}, &corev1.Namespace{}),
		"tenant namespace must be left in place")
}

func TestNamespaceConflictIsNotAdopted(t *testing.T) {
	squatter := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "tenant-alpha", Labels: map[string]string{"owner": "someone-else"}}}
	c := newFakeClient(t, newTenant("alpha"), squatter)
	r := newReconciler(t, c)

	res, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)
	require.Positive(t, res.RequeueAfter)

	tenant := getTenant(t, c, "alpha")
	requireCondition(t, tenant, tenancyv1alpha1.ConditionNamespaceReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonNamespaceConflict)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionAddressesAllocated, metav1.ConditionUnknown, tenancyv1alpha1.ReasonPending)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonStageFailed)
	require.Empty(t, tenant.Status.IPv4Prefix, "later stages must not run after a failed stage")

	ns := &corev1.Namespace{}
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Name: "tenant-alpha"}, ns))
	require.Equal(t, map[string]string{"owner": "someone-else"}, ns.Labels, "foreign namespace must be untouched")

	err = c.Get(context.Background(), types.NamespacedName{Namespace: "tenant-alpha", Name: DefaultDenyPolicyName}, &networkingv1.NetworkPolicy{})
	require.True(t, apierrors.IsNotFound(err))
}

func TestInvalidNameHasNoSideEffects(t *testing.T) {
	// The fake client bypasses CEL admission, modelling a CRD installed
	// without its validation rules.
	c := newFakeClient(t, newTenant("derp"))
	r := newReconciler(t, c)

	_, err := reconcileTenant(t, r, "derp")
	require.NoError(t, err)

	tenant := getTenant(t, c, "derp")
	requireCondition(t, tenant, tenancyv1alpha1.ConditionReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonInvalidName)
	require.Empty(t, tenant.Status.IPv4Prefix)

	err = c.Get(context.Background(), types.NamespacedName{Name: "tenant-derp"}, &corev1.Namespace{})
	require.True(t, apierrors.IsNotFound(err), "no namespace for an invalid name")

	err = c.Get(context.Background(), fakeLedgerKey, &corev1.ConfigMap{})
	require.True(t, apierrors.IsNotFound(err), "no allocation for an invalid name")
}

func TestDefaultDenyDriftIsRestored(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	r := newReconciler(t, c)

	_, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	key := types.NamespacedName{Namespace: "tenant-alpha", Name: DefaultDenyPolicyName}
	np := &networkingv1.NetworkPolicy{}
	require.NoError(t, c.Get(context.Background(), key, np))

	np.Spec.Ingress = []networkingv1.NetworkPolicyIngressRule{{}} // allow all ingress
	require.NoError(t, c.Update(context.Background(), np))

	_, err = reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	require.NoError(t, c.Get(context.Background(), key, np))
	require.Empty(t, np.Spec.Ingress, "weakened default-deny must be restored")
}

func TestTenantForObject(t *testing.T) {
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "tenant-alpha", Labels: tenantLabels("alpha")}}
	require.Equal(t, "alpha", tenantForObject(context.Background(), ns)[0].Name)

	unlabelled := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "kube-system"}}
	require.Empty(t, tenantForObject(context.Background(), unlabelled))
}
