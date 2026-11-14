package verify

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Spec "Fan-out decision": one test row per line of the decision table.
func TestDecisionTable(t *testing.T) {
	type build func(t *testing.T) []Target

	hang := func(t *testing.T) Target {
		t.Helper()

		tn, _ := hanging(t)

		return tn.target("slow")
	}

	tests := []struct {
		name       string
		targets    build
		listErr    error
		allow      bool
		reason     string
		failReason string
	}{
		{
			name:    "admit plus timeout admits",
			targets: func(t *testing.T) []Target { return []Target{admitting(t).target("alpha"), hang(t)} },
			allow:   true, reason: ReasonTenantAdmit,
		},
		{
			name:    "admit plus error admits",
			targets: func(t *testing.T) []Target { return []Target{unreachable(t), admitting(t).target("alpha")} },
			allow:   true, reason: ReasonTenantAdmit,
		},
		{
			name:    "admit plus deny admits",
			targets: func(t *testing.T) []Target { return []Target{denying(t).target("bravo"), admitting(t).target("alpha")} },
			allow:   true, reason: ReasonTenantAdmit,
		},
		{
			name:    "deny plus timeout fails closed",
			targets: func(t *testing.T) []Target { return []Target{denying(t).target("bravo"), hang(t)} },
			reason:  ReasonFailClosed, failReason: OutcomeTimeout,
		},
		{
			name: "deny plus non-200 fails closed",
			targets: func(t *testing.T) []Target {
				return []Target{denying(t).target("bravo"), failingStatus(t, http.StatusInternalServerError).target("alpha")}
			},
			reason: ReasonFailClosed, failReason: OutcomeStatus,
		},
		{
			name:    "all errors fail closed",
			targets: func(t *testing.T) []Target { return []Target{unreachable(t), unreachable(t)} },
			reason:  ReasonFailClosed, failReason: OutcomeError,
		},
		{
			name:    "all deny denies",
			targets: func(t *testing.T) []Target { return []Target{denying(t).target("alpha"), denying(t).target("bravo")} },
			reason:  ReasonAllDeny,
		},
		{
			name:    "no Ready tenants denies",
			targets: func(*testing.T) []Target { return nil },
			reason:  ReasonNoTenants,
		},
		{
			name:    "tenant list failure fails closed",
			targets: func(*testing.T) []Target { return nil },
			listErr: errors.New("cache not synced"),
			reason:  ReasonFailClosed, failReason: OutcomeTenantList,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lister := &staticLister{targets: tt.targets(t), err: tt.listErr}
			f, m := newTestFanout(t, lister, fastConfig())

			d := f.Decide(context.Background(), Request{NodeKey: testKey(1)})

			require.Equal(t, tt.allow, d.Allow)
			require.Equal(t, tt.reason, d.Reason)
			require.Equal(t, tt.failReason, d.FailReason)
			require.InDelta(t, 1, counter(m.Decisions, decisionLabel(tt.allow), tt.reason), 0)

			wantFailClosed := 0.0
			if tt.reason == ReasonFailClosed {
				wantFailClosed = 1
			}

			require.InDelta(t, wantFailClosed, counter(m.FailClosed, tt.failReason), 0,
				"the fail-closed metric increments exactly when a failure caused the deny")
		})
	}
}

// Spec "Admit plus timeout": outstanding calls are cancelled, and the
// decision does not wait for the slow tenant's timeout.
func TestAdmitCancelsOutstandingCalls(t *testing.T) {
	slow, cancelled := hanging(t)
	lister := &staticLister{targets: []Target{slow.target("slow"), admitting(t).target("alpha")}}

	cfg := DefaultConfig() // 2 s tenant timeout: an admit must not wait for it.
	f, _ := newTestFanout(t, lister, cfg)

	start := time.Now()
	d := f.Decide(context.Background(), Request{NodeKey: testKey(2)})

	require.True(t, d.Allow)
	require.Less(t, time.Since(start), cfg.TenantTimeout, "an admit returns before the slow tenant times out")
	require.Eventually(t, func() bool {
		select {
		case <-cancelled:
			return true
		default:
			return false
		}
	}, time.Second, 10*time.Millisecond, "the slow tenant's request must be cancelled")
}

// Spec "Slow tenant": a tenant that never answers, with no admit, is denied
// before the overall deadline, which is below the derper's own timeout.
func TestSlowTenantDeniesBeforeDeadline(t *testing.T) {
	slow, _ := hanging(t)
	lister := &staticLister{targets: []Target{slow.target("slow"), denying(t).target("bravo")}}
	cfg := fastConfig()
	f, _ := newTestFanout(t, lister, cfg)

	start := time.Now()
	d := f.Decide(context.Background(), Request{NodeKey: testKey(3)})

	require.False(t, d.Allow)
	require.Equal(t, ReasonFailClosed, d.Reason)
	require.Less(t, time.Since(start), DerperVerifyTimeout)
}

// The overall deadline ends the decision even when queued calls have not
// started; they count as timeouts.
func TestOverallDeadlineCountsUnansweredAsTimeout(t *testing.T) {
	const calls = 3

	targets := make([]Target, 0, calls)

	for range calls {
		tn, _ := hanging(t)
		targets = append(targets, tn.target("slow"))
	}

	cfg := fastConfig()
	cfg.TenantTimeout, cfg.Deadline, cfg.Concurrency = 100*time.Millisecond, 150*time.Millisecond, 1
	f, m := newTestFanout(t, &staticLister{targets: targets}, cfg)

	start := time.Now()
	d := f.Decide(context.Background(), Request{NodeKey: testKey(4)})

	require.False(t, d.Allow)
	require.Equal(t, ReasonFailClosed, d.Reason)
	require.Equal(t, OutcomeTimeout, d.FailReason)
	require.Less(t, time.Since(start), time.Second)
	require.InDelta(t, 1, counter(m.FailClosed, OutcomeTimeout), 0)
}

// Spec "Unregistered node key": a key no tenant knows is denied even when
// every tenant answers.
func TestUnregisteredKeyDenied(t *testing.T) {
	known := testKey(10)
	answer := func(w http.ResponseWriter, _ *http.Request, req admitRequest) { allowJSON(w, req.NodePublic == known) }
	lister := &staticLister{targets: []Target{newTenant(t, answer).target("alpha"), newTenant(t, answer).target("bravo")}}
	f, _ := newTestFanout(t, lister, fastConfig())

	require.False(t, f.Decide(context.Background(), Request{NodeKey: testKey(11)}).Allow)
	require.True(t, f.Decide(context.Background(), Request{NodeKey: known}).Allow)
}

// A 200 without an Allow field, or with garbage, is a failure, not a deny.
func TestMalformedTenantAnswerFailsClosed(t *testing.T) {
	for name, body := range map[string]string{"no Allow field": `{}`, "not JSON": `nope`} {
		t.Run(name, func(t *testing.T) {
			tn := newTenant(t, func(w http.ResponseWriter, _ *http.Request, _ admitRequest) { _, _ = w.Write([]byte(body)) })
			f, _ := newTestFanout(t, &staticLister{targets: []Target{tn.target("alpha")}}, fastConfig())

			d := f.Decide(context.Background(), Request{NodeKey: testKey(5)})
			require.False(t, d.Allow)
			require.Equal(t, ReasonFailClosed, d.Reason)
			require.Equal(t, OutcomeError, d.FailReason)
		})
	}
}

// A redirect is not followed: it is a non-200 failure.
func TestRedirectIsNotFollowed(t *testing.T) {
	target := admitting(t)
	redirect := newTenant(t, func(w http.ResponseWriter, r *http.Request, _ admitRequest) {
		http.Redirect(w, r, target.srv.URL+Path, http.StatusTemporaryRedirect)
	})
	f, _ := newTestFanout(t, &staticLister{targets: []Target{redirect.target("alpha")}}, fastConfig())

	d := f.Decide(context.Background(), Request{NodeKey: testKey(6)})
	require.False(t, d.Allow)
	require.Equal(t, OutcomeStatus, d.FailReason)
	require.Zero(t, target.calls.Load())
}

// Spec "Bounded and observable fan-out": never more than Concurrency calls
// in flight.
func TestConcurrencyBound(t *testing.T) {
	const (
		tenants = 10
		limit   = 3
	)

	var inFlight, maxInFlight, arrived atomic.Int32

	release := make(chan struct{})

	gate := func(w http.ResponseWriter, r *http.Request, _ admitRequest) {
		arrived.Add(1)

		n := inFlight.Add(1)
		for {
			old := maxInFlight.Load()
			if n <= old || maxInFlight.CompareAndSwap(old, n) {
				break
			}
		}

		select {
		case <-release:
		case <-r.Context().Done():
		}

		inFlight.Add(-1)
		allowJSON(w, false)
	}

	targets := make([]Target, 0, tenants)
	for range tenants {
		targets = append(targets, newTenant(t, gate).target("t"))
	}

	cfg := DefaultConfig()
	cfg.Concurrency = limit
	f, m := newTestFanout(t, &staticLister{targets: targets}, cfg)

	done := make(chan Decision, 1)

	go func() { done <- f.Decide(context.Background(), Request{NodeKey: testKey(7)}) }()

	require.Eventually(t, func() bool { return arrived.Load() == limit }, time.Second, 5*time.Millisecond)
	require.Equal(t, int32(limit), arrived.Load(), "no call may start while all slots are busy")

	close(release)

	d := <-done
	require.Equal(t, ReasonAllDeny, d.Reason)
	require.Equal(t, int32(tenants), arrived.Load())
	require.LessOrEqual(t, maxInFlight.Load(), int32(limit))
	require.InDelta(t, tenants, counter(m.TenantCalls, OutcomeDeny), 0)
}

func TestConfigValidate(t *testing.T) {
	require.NoError(t, DefaultConfig().Validate())

	for name, mutate := range map[string]func(*Config){
		"zero tenant timeout":         func(c *Config) { c.TenantTimeout = 0 },
		"deadline below tenant":       func(c *Config) { c.Deadline = c.TenantTimeout / 2 },
		"deadline at derper timeout":  func(c *Config) { c.Deadline = DerperVerifyTimeout },
		"zero concurrency":            func(c *Config) { c.Concurrency = 0 },
		"negative cache TTL":          func(c *Config) { c.CacheTTL = -time.Second },
		"cache TTL above the maximum": func(c *Config) { c.CacheTTL = 2 * MaxCacheTTL },
		"negative cache size":         func(c *Config) { c.CacheSize = -1 },
	} {
		t.Run(name, func(t *testing.T) {
			c := DefaultConfig()
			mutate(&c)
			require.ErrorIs(t, c.Validate(), ErrInvalidConfig)
		})
	}
}

// Spec "Admit plus timeout": an admit already buffered when the overall
// deadline fires still wins. Both select cases are ready on every
// iteration (the context is cancelled before collect runs and the admit is
// already in the channel), so without draining the buffer first the
// timeout branch would win about half of the iterations.
func TestCollect_BufferedAdmitWinsOverDeadline(t *testing.T) {
	f, m := newTestFanout(t, &staticLister{}, fastConfig())

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	const iterations = 200
	for range iterations {
		results := make(chan tenantResult, 3)
		results <- tenantResult{tenant: "slow", outcome: OutcomeTimeout}
		results <- tenantResult{tenant: "alpha", outcome: OutcomeAdmit}

		d, _ := f.collect(ctx, Request{NodeKey: testKey(20)}, results, 3)
		require.Equal(t, Decision{Allow: true, Reason: ReasonTenantAdmit}, d)
	}

	require.InDelta(t, iterations, counter(m.TenantAdmits, "alpha"), 0)
}

// When nothing buffered admits, the deadline still fails closed and the
// unanswered tenants count as timeouts.
func TestCollect_DeadlineWithoutBufferedAdmitFailsClosed(t *testing.T) {
	f, _ := newTestFanout(t, &staticLister{}, fastConfig())

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	results := make(chan tenantResult, 3)
	results <- tenantResult{tenant: "bravo", outcome: OutcomeDeny}

	d, _ := f.collect(ctx, Request{NodeKey: testKey(21)}, results, 3)
	require.Equal(t, Decision{Reason: ReasonFailClosed, FailReason: OutcomeTimeout}, d)
}
