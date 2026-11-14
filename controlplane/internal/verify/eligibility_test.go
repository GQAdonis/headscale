package verify

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
)

// keyTenant admits exactly the given node keys.
func keyTenant(t *testing.T, keys ...string) *tenant {
	t.Helper()

	known := map[string]bool{}
	for _, k := range keys {
		known[k] = true
	}

	return newTenant(t, func(w http.ResponseWriter, _ *http.Request, req admitRequest) { allowJSON(w, known[req.NodePublic]) })
}

func skipped(name, reason string) Target {
	return Target{Tenant: name, Skip: reason}
}

func noCacheConfig() Config {
	cfg := fastConfig()
	cfg.CacheTTL = 0

	return cfg
}

// Release decision 10: eligibility is read from deletionTimestamp and
// spec.suspend, whatever the Ready condition says; deletion wins over
// suspension (decision 11).
func TestKubeTenantListerEligibility(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, tenancyv1alpha1.AddToScheme(scheme))

	now := metav1.Now()

	deleting := tenantWithReady("gamma", metav1.ConditionTrue)
	deleting.DeletionTimestamp = &now
	deleting.Finalizers = []string{tenancyv1alpha1.DeletionGuardFinalizer}

	suspended := tenantWithReady("alpha", metav1.ConditionTrue)
	suspended.Spec.Suspend = true

	both := tenantWithReady("delta", metav1.ConditionFalse)
	both.Spec.Suspend = true
	both.DeletionTimestamp = &now
	both.Finalizers = []string{tenancyv1alpha1.DeletionGuardFinalizer}

	notReadySuspended := tenantWithReady("echo", "")
	notReadySuspended.Spec.Suspend = true

	reader := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		deleting, suspended, both, notReadySuspended,
		tenantWithReady("bravo", metav1.ConditionTrue),
		tenantWithReady("charlie", metav1.ConditionFalse),
	).Build()

	targets, err := KubeTenantLister{Reader: reader}.ReadyTenants(context.Background())
	require.NoError(t, err)
	require.Equal(t, []Target{
		{Tenant: "alpha", Skip: ReasonTenantSuspended},
		{Tenant: "bravo", URL: "http://headscale.tenant-bravo.svc:8080/verify"},
		{Tenant: "delta", Skip: ReasonTenantDeleting},
		{Tenant: "echo", Skip: ReasonTenantSuspended},
		{Tenant: "gamma", Skip: ReasonTenantDeleting},
	}, targets)
}

// Spec "Deleting tenant's key denied" and "Suspended tenant's key denied":
// a key admitted by a tenant is denied once that tenant is deleting or
// suspended, with the matching reason and counter, while a live tenant's
// key is still admitted. The skipped tenant is never asked.
func TestIneligibleTenantKeyDenied(t *testing.T) {
	for _, reason := range []string{ReasonTenantDeleting, ReasonTenantSuspended} {
		t.Run(reason, func(t *testing.T) {
			gammaKey, bravoKey := testKey(300), testKey(301)
			gamma := keyTenant(t, gammaKey)
			bravo := keyTenant(t, bravoKey)

			lister := &staticLister{targets: []Target{gamma.target("gamma"), bravo.target("bravo")}}
			f, m := newTestFanout(t, lister, noCacheConfig())

			require.True(t, f.Decide(context.Background(), Request{NodeKey: gammaKey}).Allow, "admitted before")

			lister.targets = []Target{skipped("gamma", reason), bravo.target("bravo")}
			gammaCalls := gamma.calls.Load()

			d := f.Decide(context.Background(), Request{NodeKey: gammaKey})
			require.Equal(t, Decision{Reason: reason}, d)
			require.Equal(t, gammaCalls, gamma.calls.Load(), "a skipped tenant is never asked")
			require.InDelta(t, 1, counter(m.Decisions, DecisionDeny, reason), 0)

			d = f.Decide(context.Background(), Request{NodeKey: bravoKey})
			require.Equal(t, Decision{Allow: true, Reason: ReasonTenantAdmit}, d, "a live tenant's key is still admitted")
		})
	}
}

// Normal tenants are unaffected, and a deny is attributed only to the
// key's own last admitter (the rejected alternative would label every
// unknown key tenant_deleting whenever any tenant is deleting).
func TestEligibilityNormalTenantsAndUnknownKeys(t *testing.T) {
	aKey := testKey(310)
	alpha := keyTenant(t, aKey)

	lister := &staticLister{targets: []Target{alpha.target("alpha"), skipped("gamma", ReasonTenantDeleting)}}
	f, m := newTestFanout(t, lister, noCacheConfig())

	require.Equal(t, Decision{Allow: true, Reason: ReasonTenantAdmit}, f.Decide(context.Background(), Request{NodeKey: aKey}))
	require.Equal(t, Decision{Reason: ReasonAllDeny}, f.Decide(context.Background(), Request{NodeKey: testKey(311)}),
		"an unknown key is not attributed to the deleting tenant")
	require.InDelta(t, 0, counter(m.Decisions, DecisionDeny, ReasonTenantDeleting), 0)

	lister.targets = []Target{skipped("gamma", ReasonTenantDeleting)}
	require.Equal(t, Decision{Reason: ReasonNoTenants}, f.Decide(context.Background(), Request{NodeKey: testKey(312)}),
		"with only skipped tenants an unknown key keeps reason no_tenants")
}

// Spec "Cached admit not honored after delete": an admit cached within the
// TTL is dropped as soon as its tenant gets a deletion timestamp.
func TestCachedAdmitFromIneligibleTenantDropped(t *testing.T) {
	key := testKey(320)
	gamma := keyTenant(t, key)
	bravo := keyTenant(t)
	clock := newFakeClock()

	lister := &staticLister{targets: []Target{gamma.target("gamma"), bravo.target("bravo")}}
	f, m := newTestFanout(t, lister, fastConfig())
	f.now = clock.Now
	f.cache.now = clock.Now

	require.True(t, f.Decide(context.Background(), Request{NodeKey: key}).Allow)
	require.Equal(t, Decision{Allow: true, Reason: ReasonCache}, f.Decide(context.Background(), Request{NodeKey: key}),
		"cached while gamma is eligible")

	lister.targets = []Target{skipped("gamma", ReasonTenantDeleting), bravo.target("bravo")}

	d := f.Decide(context.Background(), Request{NodeKey: key})
	require.Equal(t, Decision{Reason: ReasonTenantDeleting}, d, "denied within the TTL")
	require.Zero(t, f.cache.len(), "the entry is dropped")
	require.InDelta(t, 1, counter(m.Decisions, DecisionAdmit, ReasonCache), 0)
}

// A cached admit is not honored when tenants cannot be listed: eligibility
// cannot be confirmed, so the request falls through and fails closed.
func TestCachedAdmitNeedsEligibilityCheck(t *testing.T) {
	key := testKey(330)
	gamma := keyTenant(t, key)
	lister := &staticLister{targets: []Target{gamma.target("gamma")}}
	f, _ := newTestFanout(t, lister, fastConfig())

	require.True(t, f.Decide(context.Background(), Request{NodeKey: key}).Allow)

	lister.err = context.DeadlineExceeded

	d := f.Decide(context.Background(), Request{NodeKey: key})
	require.Equal(t, Decision{Reason: ReasonFailClosed, FailReason: OutcomeTenantList}, d)
}

// An attributed deny caused by a failing eligible tenant still counts as
// fail-closed.
func TestAttributedDenyKeepsFailClosedMetric(t *testing.T) {
	key := testKey(340)
	gamma := keyTenant(t, key)
	lister := &staticLister{targets: []Target{gamma.target("gamma")}}
	f, m := newTestFanout(t, lister, noCacheConfig())

	require.True(t, f.Decide(context.Background(), Request{NodeKey: key}).Allow)

	lister.targets = []Target{skipped("gamma", ReasonTenantSuspended), unreachable(t)}

	d := f.Decide(context.Background(), Request{NodeKey: key})
	require.Equal(t, Decision{Reason: ReasonTenantSuspended, FailReason: OutcomeError}, d)
	require.InDelta(t, 1, counter(m.FailClosed, OutcomeError), 0)
}

// The attribution record is bounded (least recently admitted evicted
// first) and never admits.
func TestAttributionBound(t *testing.T) {
	a := newAttribution(2)

	a.record(testKey(1), "alpha")
	a.record(testKey(2), "bravo")
	a.record(testKey(1), "gamma") // refresh: key 1 becomes most recent
	a.record(testKey(3), "delta") // evicts key 2

	require.Equal(t, 2, a.len())

	_, ok := a.lastAdmitter(testKey(2))
	require.False(t, ok, "least recently admitted key evicted")

	owner, ok := a.lastAdmitter(testKey(1))
	require.True(t, ok)
	require.Equal(t, "gamma", owner, "the last admitter wins")

	disabled := newAttribution(0)
	disabled.record(testKey(1), "alpha")
	require.Zero(t, disabled.len())
}

// Attribution never admits: a key whose last admitter is eligible but now
// denies it is denied with the ordinary reason.
func TestAttributionNeverAdmits(t *testing.T) {
	key := testKey(350)

	var allowed atomic.Bool

	alpha := switchable(t, &allowed)
	allowed.Store(true)

	lister := &staticLister{targets: []Target{alpha.target("alpha")}}
	f, _ := newTestFanout(t, lister, noCacheConfig())

	require.True(t, f.Decide(context.Background(), Request{NodeKey: key}).Allow)

	allowed.Store(false)

	require.Equal(t, Decision{Reason: ReasonAllDeny}, f.Decide(context.Background(), Request{NodeKey: key}))
}
