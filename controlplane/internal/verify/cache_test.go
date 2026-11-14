package verify

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// fakeClock is a settable time source for cache expiry.
type fakeClock struct{ now atomic.Int64 }

func newFakeClock() *fakeClock {
	c := &fakeClock{}
	c.now.Store(time.Date(2026, 11, 11, 0, 0, 0, 0, time.UTC).UnixNano())

	return c
}

func (c *fakeClock) Now() time.Time          { return time.Unix(0, c.now.Load()) }
func (c *fakeClock) Advance(d time.Duration) { c.now.Add(int64(d)) }

// switchable answers Allow according to a flag the test flips.
func switchable(t *testing.T, allow *atomic.Bool) *tenant {
	t.Helper()

	return newTenant(t, func(w http.ResponseWriter, _ *http.Request, _ admitRequest) { allowJSON(w, allow.Load()) })
}

func cachedFanout(t *testing.T, tn *tenant, clock *fakeClock) (*Fanout, *Metrics) {
	t.Helper()

	f, m := newTestFanout(t, &staticLister{targets: []Target{tn.target("alpha")}}, fastConfig())
	f.now = clock.Now
	f.cache.now = clock.Now

	return f, m
}

// Spec "Admit-only caching": an admit is served from the cache within the
// TTL without asking tenants again.
func TestAdmitIsCached(t *testing.T) {
	var allow atomic.Bool
	allow.Store(true)

	tn := switchable(t, &allow)
	f, m := cachedFanout(t, tn, newFakeClock())
	key := testKey(20)

	require.True(t, f.Decide(context.Background(), Request{NodeKey: key}).Allow)

	allow.Store(false)

	d := f.Decide(context.Background(), Request{NodeKey: key})
	require.True(t, d.Allow)
	require.Equal(t, ReasonCache, d.Reason)
	require.Equal(t, int32(1), tn.calls.Load(), "a cached admit asks no tenant")
	require.InDelta(t, 1, counter(m.Decisions, DecisionAdmit, ReasonCache), 0)
}

// Spec "Newly registered node": a deny is never cached, so the node is
// admitted on the reconnect after it registers.
func TestDenyIsNeverCached(t *testing.T) {
	var allow atomic.Bool

	tn := switchable(t, &allow)
	f, _ := cachedFanout(t, tn, newFakeClock())
	key := testKey(21)

	require.False(t, f.Decide(context.Background(), Request{NodeKey: key}).Allow)
	require.Zero(t, f.cache.len())

	allow.Store(true) // the node registers in the tenant

	d := f.Decide(context.Background(), Request{NodeKey: key})
	require.True(t, d.Allow)
	require.Equal(t, ReasonTenantAdmit, d.Reason)
}

// After the TTL a removed key is asked about again and denied.
func TestCachedAdmitExpires(t *testing.T) {
	var allow atomic.Bool
	allow.Store(true)

	clock := newFakeClock()
	tn := switchable(t, &allow)
	f, _ := cachedFanout(t, tn, clock)
	key := testKey(22)

	require.True(t, f.Decide(context.Background(), Request{NodeKey: key}).Allow)

	allow.Store(false) // the node is removed from its tenant
	clock.Advance(f.cfg.CacheTTL)

	d := f.Decide(context.Background(), Request{NodeKey: key})
	require.False(t, d.Allow)
	require.Equal(t, ReasonAllDeny, d.Reason)
}

// Caches are per node key: one key's admit never admits another key.
func TestCacheIsPerKey(t *testing.T) {
	known := testKey(23)
	tn := newTenant(t, func(w http.ResponseWriter, _ *http.Request, req admitRequest) { allowJSON(w, req.NodePublic == known) })
	f, _ := cachedFanout(t, tn, newFakeClock())

	require.True(t, f.Decide(context.Background(), Request{NodeKey: known}).Allow)
	require.False(t, f.Decide(context.Background(), Request{NodeKey: testKey(24)}).Allow)
}

func TestCacheDisabled(t *testing.T) {
	var allow atomic.Bool
	allow.Store(true)

	tn := switchable(t, &allow)
	cfg := fastConfig()
	cfg.CacheTTL = 0
	f, _ := newTestFanout(t, &staticLister{targets: []Target{tn.target("alpha")}}, cfg)

	require.True(t, f.Decide(context.Background(), Request{NodeKey: testKey(25)}).Allow)
	require.True(t, f.Decide(context.Background(), Request{NodeKey: testKey(25)}).Allow)
	require.Equal(t, int32(2), tn.calls.Load())
}

// The cache is bounded and never evicts live entries early.
func TestCacheBound(t *testing.T) {
	clock := newFakeClock()
	c := newAdmitCache(time.Second, 2, clock.Now)

	admitted := func(key string) bool {
		_, ok := c.admitted(key)

		return ok
	}

	c.storeAdmit(testKey(1), "alpha")
	c.storeAdmit(testKey(2), "alpha")
	c.storeAdmit(testKey(3), "alpha") // full: not cached

	require.True(t, admitted(testKey(1)))
	require.True(t, admitted(testKey(2)))
	require.False(t, admitted(testKey(3)))

	c.storeAdmit(testKey(1), "bravo") // refreshing an existing key is allowed when full
	require.Equal(t, 2, c.len())

	tenant, ok := c.admitted(testKey(1))
	require.True(t, ok)
	require.Equal(t, "bravo", tenant, "the entry records the admitting tenant")

	clock.Advance(2 * time.Second)
	c.storeAdmit(testKey(3), "alpha") // expired entries are swept to make room
	require.True(t, admitted(testKey(3)))
	require.Equal(t, 1, c.len())
}
