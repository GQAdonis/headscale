package verify

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
)

// tenantCallOutcomes are every label value TenantCalls can carry.
var tenantCallOutcomes = []string{OutcomeAdmit, OutcomeDeny, OutcomeTimeout, OutcomeStatus, OutcomeError, OutcomeCancelled}

// totalTenantCalls sums TenantCalls over every outcome.
func totalTenantCalls(m *Metrics) float64 {
	var total float64

	for _, outcome := range tenantCallOutcomes {
		total += counter(m.TenantCalls, outcome)
	}

	return total
}

// histogramCount returns the number of observations in h.
func histogramCount(t *testing.T, h prometheus.Histogram) uint64 {
	t.Helper()

	var out dto.Metric
	require.NoError(t, h.Write(&out))

	return out.GetHistogram().GetSampleCount()
}

// keepOrder disables the shuffle so targets are dispatched in list order.
func keepOrder([]Target) {}

// Spec "Early admit still counts every call" (W-17): three tenants are
// called, the first answer is an admit and the other two calls are
// cancelled; the tenant-call metric still increases by three. Before the
// fix only the collected admit was counted (1).
func TestFanout_EarlyAdmitCountsEveryDispatchedCall(t *testing.T) {
	var arrived atomic.Int32

	bothArrived := make(chan struct{})
	slowAnswer := func(_ http.ResponseWriter, r *http.Request, _ admitRequest) {
		if arrived.Add(1) == 2 {
			close(bothArrived)
		}

		<-r.Context().Done()
	}
	slowA := newTenant(t, slowAnswer)
	slowB := newTenant(t, slowAnswer)

	// The admit waits until both other calls are in flight, so all three
	// are dispatched before the decision is reached.
	admit := newTenant(t, func(w http.ResponseWriter, _ *http.Request, _ admitRequest) {
		select {
		case <-bothArrived:
		case <-time.After(time.Second):
		}

		allowJSON(w, true)
	})

	lister := &staticLister{targets: []Target{slowA.target("slow-a"), slowB.target("slow-b"), admit.target("alpha")}}
	cfg := DefaultConfig() // tenant timeout 2 s: the slow calls end by cancellation
	f, m := newTestFanout(t, lister, cfg)
	f.shuffle = keepOrder

	d := f.Decide(context.Background(), Request{NodeKey: testKey(200)})

	require.Equal(t, Decision{Allow: true, Reason: ReasonTenantAdmit}, d)
	require.Equal(t, int32(2), arrived.Load(), "both slow calls were in flight")
	require.InDelta(t, 3, totalTenantCalls(m), 0, "every dispatched call is counted")
	require.InDelta(t, 1, counter(m.TenantCalls, OutcomeAdmit), 0)
	require.InDelta(t, 2, counter(m.TenantCalls, OutcomeCancelled), 0,
		"calls cancelled by the early admit are counted as cancelled, not as failures")
	require.InDelta(t, 0, counter(m.TenantCalls, OutcomeError), 0)
}

// W-17: calls cut off by the overall deadline are counted (as timeouts)
// although their results are never collected.
func TestFanout_DeadlineCountsInFlightCalls(t *testing.T) {
	slowA, _ := hanging(t)
	slowB, _ := hanging(t)

	cfg := fastConfig()
	cfg.TenantTimeout, cfg.Deadline = 100*time.Millisecond, 150*time.Millisecond
	f, m := newTestFanout(t, &staticLister{targets: []Target{slowA.target("a"), slowB.target("b")}}, cfg)

	d := f.Decide(context.Background(), Request{NodeKey: testKey(201)})

	require.Equal(t, Decision{Reason: ReasonFailClosed, FailReason: OutcomeTimeout}, d)
	require.InDelta(t, 2, counter(m.TenantCalls, OutcomeTimeout), 0)
	require.InDelta(t, 2, totalTenantCalls(m), 0)
}

// W-17: every call that reached a tenant is counted, and no call is counted
// twice. Whether the dispatcher starts one more call as the deadline fires
// is a race (select between a free slot and ctx.Done), so the upper bound
// is the number of targets, not the number reached.
func TestFanout_DeadlineCountsEachCallOnce(t *testing.T) {
	const calls = 4

	targets := make([]Target, 0, calls)
	tenants := make([]*tenant, 0, calls)

	for range calls {
		tn, _ := hanging(t)
		tenants = append(tenants, tn)
		targets = append(targets, tn.target("slow"))
	}

	cfg := fastConfig()
	cfg.TenantTimeout, cfg.Deadline, cfg.Concurrency = 100*time.Millisecond, 150*time.Millisecond, 1
	f, m := newTestFanout(t, &staticLister{targets: targets}, cfg)

	d := f.Decide(context.Background(), Request{NodeKey: testKey(202)})
	require.False(t, d.Allow)

	var reached int32
	for _, tn := range tenants {
		reached += tn.calls.Load()
	}

	total := totalTenantCalls(m)
	require.GreaterOrEqual(t, total, float64(reached), "every call that reached a tenant is counted")
	require.LessOrEqual(t, total, float64(len(targets)), "no call is counted twice")
}

// W-18 (metrics): every decision path is counted once in Decisions and
// observed once in Duration, cache hits included.
func TestFanout_MetricsPerDecision(t *testing.T) {
	alpha := admitting(t)
	lister := &staticLister{targets: []Target{alpha.target("alpha"), denying(t).target("bravo")}}
	f, m := newTestFanout(t, lister, fastConfig())

	require.True(t, f.Decide(context.Background(), Request{NodeKey: testKey(210)}).Allow)
	require.True(t, f.Decide(context.Background(), Request{NodeKey: testKey(210)}).Allow, "cached")

	lister.targets = nil
	require.Equal(t, ReasonNoTenants, f.Decide(context.Background(), Request{NodeKey: testKey(211)}).Reason)

	lister.targets = []Target{denying(t).target("charlie")}
	require.Equal(t, ReasonAllDeny, f.Decide(context.Background(), Request{NodeKey: testKey(212)}).Reason)

	require.InDelta(t, 1, counter(m.Decisions, DecisionAdmit, ReasonTenantAdmit), 0)
	require.InDelta(t, 1, counter(m.Decisions, DecisionAdmit, ReasonCache), 0)
	require.InDelta(t, 1, counter(m.Decisions, DecisionDeny, ReasonNoTenants), 0)
	require.InDelta(t, 1, counter(m.Decisions, DecisionDeny, ReasonAllDeny), 0)
	require.Equal(t, uint64(4), histogramCount(t, m.Duration))
	require.InDelta(t, 0, counter(m.FailClosed, OutcomeTimeout), 0, "explicit denies are not fail-closed")
}

// W-18 (concurrency and caching): many concurrent decisions for one key
// are all admitted, the admit is cached, and a later decision is served
// from the cache without another tenant call. Run under -race.
func TestFanout_ConcurrentDecisionsShareTheCache(t *testing.T) {
	alpha := admitting(t)
	f, m := newTestFanout(t, &staticLister{targets: []Target{alpha.target("alpha")}}, fastConfig())

	const callers = 20

	var wg sync.WaitGroup

	decisions := make([]Decision, callers)

	for i := range callers {
		wg.Go(func() { decisions[i] = f.Decide(context.Background(), Request{NodeKey: testKey(220)}) })
	}

	wg.Wait()

	for i, d := range decisions {
		require.True(t, d.Allow, "caller %d", i)
	}

	callsBefore := alpha.calls.Load()
	require.Equal(t, float64(callsBefore), totalTenantCalls(m), "one count per tenant call")

	d := f.Decide(context.Background(), Request{NodeKey: testKey(220)})
	require.Equal(t, Decision{Allow: true, Reason: ReasonCache}, d)
	require.Equal(t, callsBefore, alpha.calls.Load(), "a cached admit asks no tenant")
}

// W-18 (ordering): with concurrency 1 the calls are made in the order the
// configured shuffle leaves the targets, and the decision stops at the
// first admit without calling the tenants after it.
func TestFanout_SequentialOrderStopsAtFirstAdmit(t *testing.T) {
	var (
		mu    sync.Mutex
		order []string
	)

	record := func(name string, allow bool) *tenant {
		return newTenant(t, func(w http.ResponseWriter, _ *http.Request, _ admitRequest) {
			mu.Lock()
			order = append(order, name)
			mu.Unlock()
			allowJSON(w, allow)
		})
	}

	targets := []Target{
		record("a", false).target("a"),
		record("b", true).target("b"),
		record("c", false).target("c"),
	}

	cfg := fastConfig()
	cfg.Concurrency = 1
	f, m := newTestFanout(t, &staticLister{targets: targets}, cfg)
	f.shuffle = keepOrder

	d := f.Decide(context.Background(), Request{NodeKey: testKey(230)})
	require.Equal(t, Decision{Allow: true, Reason: ReasonTenantAdmit}, d)

	mu.Lock()
	got := fmt.Sprint(order)
	mu.Unlock()

	// c may or may not have been dispatched before the admit cancelled
	// the dispatcher, but a and b always ran first and in order.
	require.Contains(t, []string{"[a b]", "[a b c]"}, got)
	require.InDelta(t, 1, counter(m.TenantAdmits, "b"), 0)
}
