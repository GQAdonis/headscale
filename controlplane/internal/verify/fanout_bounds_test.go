package verify

import (
	"context"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Security review 6.4, H2, M1 and M5: the fan-out is bounded globally and
// per client, never caches denies, spreads load across tenants and makes
// the admitting tenant observable.

// Review 6.4 H2: once GlobalInflight fan-outs are running, a further
// request is denied at once with reason overloaded instead of queueing.
func TestFanout_GlobalInflightDeniesImmediately(t *testing.T) {
	var arrived atomic.Int32

	release := make(chan struct{})
	slow := newTenant(t, func(w http.ResponseWriter, r *http.Request, _ admitRequest) {
		arrived.Add(1)

		select {
		case <-release:
		case <-r.Context().Done():
		}

		allowJSON(w, false)
	})

	cfg := DefaultConfig()
	cfg.GlobalInflight = 1
	f, m := newTestFanout(t, &staticLister{targets: []Target{slow.target("slow")}}, cfg)

	first := make(chan Decision, 1)

	go func() {
		first <- f.Decide(context.Background(), Request{NodeKey: testKey(40), Source: netip.MustParseAddr("192.0.2.1")})
	}()

	require.Eventually(t, func() bool { return arrived.Load() == 1 }, time.Second, 5*time.Millisecond)

	start := time.Now()
	d := f.Decide(context.Background(), Request{NodeKey: testKey(41), Source: netip.MustParseAddr("192.0.2.2")})

	require.False(t, d.Allow)
	require.Equal(t, ReasonOverloaded, d.Reason)
	require.Less(t, time.Since(start), 100*time.Millisecond, "an overloaded request must not wait")
	require.Equal(t, int32(1), arrived.Load(), "the overloaded request must not reach any tenant")
	require.InDelta(t, 1, counter(m.Decisions, DecisionDeny, ReasonOverloaded), 0)
	require.InDelta(t, 0, counter(m.FailClosed, ReasonOverloaded), 0, "overload is not a tenant failure")

	close(release)
	require.Equal(t, ReasonAllDeny, (<-first).Reason)

	// The slot is released: the next request fans out again.
	d = f.Decide(context.Background(), Request{NodeKey: testKey(42), Source: netip.MustParseAddr("192.0.2.3")})
	require.Equal(t, ReasonAllDeny, d.Reason)
}

// Review 6.4 H2: a client over its per-Source rate is denied without a
// fan-out; other clients are unaffected, and requests without a Source
// share one bucket.
func TestFanout_PerSourceRateLimited(t *testing.T) {
	tn := denying(t)

	cfg := DefaultConfig()
	cfg.PerSourceRate, cfg.PerSourceBurst = 0.001, 2
	f, m := newTestFanout(t, &staticLister{targets: []Target{tn.target("alpha")}}, cfg)

	flooder := netip.MustParseAddr("198.51.100.7")

	for i := range 2 {
		require.Equal(t, ReasonAllDeny, f.Decide(context.Background(), Request{NodeKey: testKey(50 + i), Source: flooder}).Reason)
	}

	d := f.Decide(context.Background(), Request{NodeKey: testKey(52), Source: flooder})
	require.False(t, d.Allow)
	require.Equal(t, ReasonRateLimited, d.Reason)
	require.Equal(t, int32(2), tn.calls.Load(), "a rate-limited request must not reach any tenant")
	require.InDelta(t, 1, counter(m.Decisions, DecisionDeny, ReasonRateLimited), 0)

	other := netip.MustParseAddr("198.51.100.8")
	require.Equal(t, ReasonAllDeny, f.Decide(context.Background(), Request{NodeKey: testKey(53), Source: other}).Reason,
		"another client keeps its own budget")

	for i := range 2 {
		f.Decide(context.Background(), Request{NodeKey: testKey(60 + i)})
	}

	require.Equal(t, ReasonRateLimited, f.Decide(context.Background(), Request{NodeKey: testKey(62)}).Reason,
		"requests without a Source share one bucket")
}

// The per-Source table is bounded.
func TestSourceLimiterIsBounded(t *testing.T) {
	l := newSourceLimiter(1, 1, 3)
	now := time.Now()

	for i := range 10 {
		require.True(t, l.allow(netip.AddrFrom4([4]byte{192, 0, 2, byte(i)}), now))
	}

	require.Equal(t, 3, l.len())
}

// Operator direction for review 6.4 H2 (spec shared-derp "Admit-only
// caching"): there is no negative cache. A second identical request after
// an all-deny fans out again, so a node that registers in between is
// admitted without waiting for any expiry.
func TestFanout_DenyNeverCached(t *testing.T) {
	var allow atomic.Bool

	tn := switchable(t, &allow)
	f, m := newTestFanout(t, &staticLister{targets: []Target{tn.target("alpha")}}, fastConfig())
	req := Request{NodeKey: testKey(70), Source: netip.MustParseAddr("192.0.2.70")}

	require.Equal(t, ReasonAllDeny, f.Decide(context.Background(), req).Reason)
	require.Equal(t, ReasonAllDeny, f.Decide(context.Background(), req).Reason)
	require.Equal(t, int32(2), tn.calls.Load(), "the identical second request must fan out again")

	allow.Store(true) // the node registers in its tenant

	d := f.Decide(context.Background(), req)
	require.True(t, d.Allow)
	require.Equal(t, ReasonTenantAdmit, d.Reason)
	require.Equal(t, int32(3), tn.calls.Load())
	require.InDelta(t, 2, counter(m.Decisions, DecisionDeny, ReasonAllDeny), 0)
}

// Review 6.4 H2: targets are asked in a shuffled order, and the shuffle
// works on a copy (the lister's slice is never reordered).
func TestFanout_TargetOrderShuffled(t *testing.T) {
	const tenants = 6

	var (
		mu    sync.Mutex
		order []string
	)

	targets := make([]Target, 0, tenants)

	for i := range tenants {
		name := string(rune('a' + i))
		tn := newTenant(t, func(w http.ResponseWriter, _ *http.Request, _ admitRequest) {
			mu.Lock()
			order = append(order, name)
			mu.Unlock()
			allowJSON(w, false)
		})
		targets = append(targets, tn.target(name))
	}

	original := slices.Clone(targets)

	cfg := fastConfig()
	cfg.Concurrency = 1 // calls start strictly in target order
	f, _ := newTestFanout(t, &staticLister{targets: targets}, cfg)

	seen := map[string]bool{}

	for i := range 20 {
		mu.Lock()
		order = nil
		mu.Unlock()

		require.Equal(t, ReasonAllDeny, f.Decide(context.Background(), Request{NodeKey: testKey(80 + i)}).Reason)

		mu.Lock()
		seen[strings.Join(order, "")] = true
		mu.Unlock()
	}

	require.Greater(t, len(seen), 1, "20 decisions over %d tenants all used the same order", tenants)
	require.Equal(t, original, targets, "the lister's targets must not be reordered in place")

	// The configured shuffle is what decides the order.
	f.shuffle = slices.Reverse[[]Target]

	mu.Lock()
	order = nil
	mu.Unlock()

	f.Decide(context.Background(), Request{NodeKey: testKey(99)})
	require.Equal(t, "fedcba", strings.Join(order, ""))
}

// Review 6.4 M5: every admit is counted against the tenant that admitted.
func TestFanout_CountsAdmitPerTenant(t *testing.T) {
	alpha := admitting(t)
	bravo := denying(t)
	f, m := newTestFanout(t, &staticLister{targets: []Target{alpha.target("alpha"), bravo.target("bravo")}}, fastConfig())

	for i := range 3 {
		require.True(t, f.Decide(context.Background(), Request{NodeKey: testKey(100 + i)}).Allow)
	}

	require.InDelta(t, 3, counter(m.TenantAdmits, "alpha"), 0)
	require.InDelta(t, 0, counter(m.TenantAdmits, "bravo"), 0)

	// A cached admit is not a new tenant admit.
	require.True(t, f.Decide(context.Background(), Request{NodeKey: testKey(100)}).Allow)
	require.InDelta(t, 3, counter(m.TenantAdmits, "alpha"), 0)
}

// Review 6.4 M1: the admit cache is the only cached state and its TTL is
// capped at one minute; an admit is not served after the TTL.
func TestCacheTTLIsTheOnlyCachedBound(t *testing.T) {
	require.LessOrEqual(t, MaxCacheTTL, time.Minute)

	cfg := DefaultConfig()
	cfg.CacheTTL = MaxCacheTTL + time.Nanosecond
	require.ErrorIs(t, cfg.Validate(), ErrInvalidConfig)

	cfg.CacheTTL = MaxCacheTTL
	require.NoError(t, cfg.Validate())

	clock := newFakeClock()
	c := newAdmitCache(MaxCacheTTL, 10, clock.Now)
	c.storeAdmit(testKey(110), "alpha")

	clock.Advance(MaxCacheTTL - time.Nanosecond)
	_, ok := c.admitted(testKey(110))
	require.True(t, ok)

	clock.Advance(time.Nanosecond)
	_, ok = c.admitted(testKey(110))
	require.False(t, ok, "no admit outlives MaxCacheTTL")
}

func TestConfigValidate_NewBounds(t *testing.T) {
	require.NoError(t, DefaultConfig().Validate())
	require.Equal(t, DefaultGlobalInflight, DefaultConfig().GlobalInflight)

	for name, mutate := range map[string]func(*Config){
		"zero global in-flight":    func(c *Config) { c.GlobalInflight = 0 },
		"zero per-source rate":     func(c *Config) { c.PerSourceRate = 0 },
		"negative per-source rate": func(c *Config) { c.PerSourceRate = -1 },
		"zero per-source burst":    func(c *Config) { c.PerSourceBurst = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			c := DefaultConfig()
			mutate(&c)
			require.ErrorIs(t, c.Validate(), ErrInvalidConfig)
		})
	}
}
