package ipam

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// fakeClock is a settable clock shared by allocators in one test.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{t: time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.t = c.t.Add(d)
}

// duplicateRecords returns the tenants holding more than one quarantine
// record for the same pair of prefixes: a release recorded twice.
func duplicateRecords(records []QuarantineRecord) []string {
	type key struct {
		tenant     string
		ipv4, ipv6 netip.Prefix
	}

	seen := map[key]int{}
	dups := []string{}

	for _, r := range records {
		k := key{tenant: r.Tenant, ipv4: r.IPv4, ipv6: r.IPv6}
		seen[k]++

		if seen[k] == 2 {
			dups = append(dups, r.Tenant)
		}
	}

	return dups
}

func recordsOf(records []QuarantineRecord, tenant string) []QuarantineRecord {
	out := []QuarantineRecord{}

	for _, r := range records {
		if r.Tenant == tenant {
			out = append(out, r)
		}
	}

	return out
}

// releaseScenario allocates alpha (slot 0) and bravo (slot 1), releases
// alpha and returns alpha's allocation.
func releaseScenario(t *testing.T, a *Allocator) Allocation {
	t.Helper()

	ctx := context.Background()

	alpha, err := a.Allocate(ctx, Request{Tenant: "alpha"})
	require.NoError(t, err)

	_, err = a.Allocate(ctx, Request{Tenant: "bravo"})
	require.NoError(t, err)

	require.NoError(t, a.Release(ctx, "alpha"))

	return alpha
}

// LC-3 negative control: with quarantine 0 the lowest-free-slot rule hands
// the released slots straight back, so the quarantine test below can
// detect reuse.
func TestRelease_ZeroQuarantineReusesReleasedSlot(t *testing.T) {
	clk := newFakeClock()
	a := newAllocator(t, fake.NewClientBuilder().Build(), WithQuarantine(0), WithClock(clk.Now))

	alpha := releaseScenario(t, a)

	delta, err := a.Allocate(context.Background(), Request{Tenant: "delta"})
	require.NoError(t, err)
	require.Equal(t, alpha, delta, "without quarantine the released /22 and /64 are the lowest free slots")
}

// LC-3: with quarantine > 0 the released /22 and /64 are not reused, even
// though they are the lowest slots and even when requested as Current;
// the next tenant gets the lowest slots neither allocated nor quarantined.
func TestRelease_QuarantinedSlotNotReused(t *testing.T) {
	ctx := context.Background()
	clk := newFakeClock()
	c := fake.NewClientBuilder().Build()
	a := newAllocator(t, c, WithQuarantine(time.Hour), WithClock(clk.Now))

	alpha := releaseScenario(t, a)

	delta, err := a.Allocate(ctx, Request{Tenant: "delta", Current: alpha})
	require.NoError(t, err)
	require.NotEqual(t, alpha.IPv4, delta.IPv4)
	require.NotEqual(t, alpha.IPv6, delta.IPv6)
	require.Equal(t, "100.64.8.0/22", delta.IPv4.String(), "lowest slot neither allocated nor quarantined")
	require.Equal(t, "fd7a:115c:a1e0:3::/64", delta.IPv6.String())

	recs, err := a.Quarantined(ctx)
	require.NoError(t, err)
	require.Len(t, recs, 1, "a write within the quarantine keeps the record")

	ledger := readLedger(t, c)
	require.NotContains(t, ledger, "alpha")
	require.NoError(t, CheckDisjoint(ledger))
}

// After releasedAt + quarantine (fake clock) the slots are reusable again
// and the expired record is pruned by the next ledger write; one second
// earlier they are still withheld.
func TestRelease_ReusedAfterExpiry(t *testing.T) {
	ctx := context.Background()
	clk := newFakeClock()
	a := newAllocator(t, fake.NewClientBuilder().Build(), WithQuarantine(time.Hour), WithClock(clk.Now))

	alpha := releaseScenario(t, a)

	clk.Advance(time.Hour - time.Second)

	delta, err := a.Allocate(ctx, Request{Tenant: "delta"})
	require.NoError(t, err)
	require.NotEqual(t, alpha.IPv4, delta.IPv4, "still quarantined one second before expiry")

	clk.Advance(time.Second)

	echo, err := a.Allocate(ctx, Request{Tenant: "echo"})
	require.NoError(t, err)
	require.Equal(t, alpha, echo, "expired quarantine releases the lowest slots for reuse")

	recs, err := a.Quarantined(ctx)
	require.NoError(t, err)
	require.Empty(t, recs, "the expired record is pruned on write")
}

// Release is idempotent: an absent tenant or a missing ledger is a no-op,
// and a second release keeps exactly one record holding both prefixes.
func TestRelease_Idempotent(t *testing.T) {
	ctx := context.Background()
	clk := newFakeClock()
	c := fake.NewClientBuilder().Build()
	a := newAllocator(t, c, WithQuarantine(time.Hour), WithClock(clk.Now))

	require.NoError(t, a.Release(ctx, "ghost"), "no ledger at all")
	require.True(t, apierrors.IsNotFound(c.Get(ctx, ledgerKey, &corev1.ConfigMap{})), "release must not create the ledger")

	alpha, err := a.Allocate(ctx, Request{Tenant: "alpha"})
	require.NoError(t, err)

	allocated, err := a.Allocated(ctx, "alpha")
	require.NoError(t, err)
	require.True(t, allocated)

	require.NoError(t, a.Release(ctx, "ghost"), "tenant never allocated")

	require.NoError(t, a.Release(ctx, "alpha"))

	clk.Advance(time.Minute)
	require.NoError(t, a.Release(ctx, "alpha"), "second release")
	require.NoError(t, newAllocator(t, c, WithQuarantine(time.Hour), WithClock(clk.Now)).Release(ctx, "alpha"),
		"release after an operator restart")

	allocated, err = a.Allocated(ctx, "alpha")
	require.NoError(t, err)
	require.False(t, allocated)

	recs, err := a.Quarantined(ctx)
	require.NoError(t, err)
	require.Equal(t, []QuarantineRecord{{
		Tenant:     "alpha",
		IPv4:       alpha.IPv4,
		IPv6:       alpha.IPv6,
		ReleasedAt: clk.Now().Add(-time.Minute),
	}}, recs, "one record, both families, the first release time")
}

// A reused tenant name released twice within the quarantine holds two
// records with different prefixes; neither overwrites the other.
func TestRelease_ReusedNameKeepsBothRecords(t *testing.T) {
	ctx := context.Background()
	clk := newFakeClock()
	a := newAllocator(t, fake.NewClientBuilder().Build(), WithQuarantine(time.Hour), WithClock(clk.Now))

	first, err := a.Allocate(ctx, Request{Tenant: "alpha"})
	require.NoError(t, err)
	require.NoError(t, a.Release(ctx, "alpha"))

	clk.Advance(time.Minute)

	second, err := a.Allocate(ctx, Request{Tenant: "alpha"})
	require.NoError(t, err)
	require.NotEqual(t, first, second)
	require.NoError(t, a.Release(ctx, "alpha"))

	recs, err := a.Quarantined(ctx)
	require.NoError(t, err)
	require.Len(t, recs, 2)
	require.Empty(t, duplicateRecords(recs))
	require.Equal(t, first, recs[0].allocation())
	require.Equal(t, second, recs[1].allocation())
}

// Concurrent Release and Allocate under injected resourceVersion conflicts:
// every released tenant has exactly one record and no allocation, and no
// new allocation overlaps a live or quarantined prefix.
func TestRelease_ConcurrentWithAllocateUnderConflicts(t *testing.T) {
	ctx := context.Background()
	clk := newFakeClock()

	var updates, injected atomic.Int64

	c := fake.NewClientBuilder().WithInterceptorFuncs(interceptor.Funcs{
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			if _, ok := obj.(*corev1.ConfigMap); ok && updates.Add(1)%2 == 1 {
				injected.Add(1)

				return apierrors.NewConflict(configMapsResource, obj.GetName(), errors.New("injected conflict"))
			}

			return c.Update(ctx, obj, opts...)
		},
	}).Build()

	opts := []Option{WithQuarantine(time.Hour), WithClock(clk.Now)}
	seed := newAllocator(t, c, opts...)

	const releasing, allocating = 8, 8

	for i := range releasing {
		_, err := seed.Allocate(ctx, Request{Tenant: fmt.Sprintf("old-%02d", i)})
		require.NoError(t, err)
	}

	var wg sync.WaitGroup

	errs := make(chan error, releasing+allocating)

	for i := range releasing {
		a := newAllocator(t, c, opts...)

		wg.Go(func() {
			errs <- a.Release(ctx, fmt.Sprintf("old-%02d", i))
		})
	}

	for i := range allocating {
		a := newAllocator(t, c, opts...)

		wg.Go(func() {
			_, err := a.Allocate(ctx, Request{Tenant: fmt.Sprintf("new-%02d", i)})
			errs <- err
		})
	}

	wg.Wait()
	close(errs)

	for err := range errs {
		require.NoError(t, err)
	}

	require.Positive(t, injected.Load(), "test must actually inject conflicts")

	ledger := readLedger(t, c)
	require.Len(t, ledger, allocating)

	recs, err := seed.Quarantined(ctx)
	require.NoError(t, err)
	require.Len(t, recs, releasing)
	require.Empty(t, duplicateRecords(recs))

	// Live and quarantined prefixes together must be pairwise disjoint.
	all := map[string]Allocation{}
	for name, alloc := range ledger {
		all[name] = alloc
	}

	for _, r := range recs {
		require.NotContains(t, ledger, r.Tenant, "released tenant still allocated")
		all["quarantined/"+r.Tenant] = r.allocation()
	}

	require.NoError(t, CheckDisjoint(all))
}

// raceTwoReleasers models two reconcilers (or a leader change) purging the
// same tenant: releaser A reads the ledger, then releaser B completes its
// own release before A writes, so A's write conflicts and A retries. It
// returns the resulting quarantine records.
func raceTwoReleasers(t *testing.T, isGuardDisabled bool) []QuarantineRecord {
	t.Helper()

	ctx := context.Background()
	clk := newFakeClock()
	base := fake.NewClientBuilder().Build()
	opts := []Option{WithQuarantine(time.Hour), WithClock(clk.Now)}

	seed := newAllocator(t, base, opts...)
	_, err := seed.Allocate(ctx, Request{Tenant: "zeta"})
	require.NoError(t, err)

	b := newAllocator(t, base, opts...)

	var interleaved sync.Once

	racing := interceptor.NewClient(base, interceptor.Funcs{
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			interleaved.Do(func() {
				clk.Advance(time.Second)
				require.NoError(t, b.Release(ctx, "zeta"), "releaser B")
			})

			return c.Update(ctx, obj, opts...)
		},
	})

	aOpts := opts
	if isGuardDisabled {
		aOpts = append(aOpts, WithReleaseGuardDisabled())
	}

	a := newAllocator(t, racing, aOpts...)
	require.NoError(t, a.Release(ctx, "zeta"), "releaser A")

	allocated, err := seed.Allocated(ctx, "zeta")
	require.NoError(t, err)
	require.False(t, allocated)

	recs, err := seed.Quarantined(ctx)
	require.NoError(t, err)

	return recs
}

// LC-7: two releasers racing on one tenant leave exactly one record; with
// the idempotency guard disabled (test hook) the same interleaving records
// the release twice, and the duplicate check catches it.
func TestRelease_TwoReconcilersOneRecord(t *testing.T) {
	t.Run("guard enabled yields one record", func(t *testing.T) {
		recs := raceTwoReleasers(t, false)
		require.Len(t, recordsOf(recs, "zeta"), 1)
		require.Empty(t, duplicateRecords(recs))
	})

	t.Run("guard disabled duplicate is detected", func(t *testing.T) {
		recs := raceTwoReleasers(t, true)
		require.Len(t, recordsOf(recs, "zeta"), 2, "negative control must produce the duplicate")
		require.Equal(t, []string{"zeta"}, duplicateRecords(recs), "the duplicate check must detect it")
	})
}

// LC-7 under real concurrency: many allocator instances releasing the
// same tenant at once record it exactly once.
func TestRelease_ConcurrentReleasersOneRecord(t *testing.T) {
	ctx := context.Background()
	clk := newFakeClock()
	c := fake.NewClientBuilder().Build()
	opts := []Option{WithQuarantine(time.Hour), WithClock(clk.Now)}

	seed := newAllocator(t, c, opts...)
	_, err := seed.Allocate(ctx, Request{Tenant: "zeta"})
	require.NoError(t, err)

	const releasers = 16

	var wg sync.WaitGroup

	errs := make(chan error, releasers)

	for range releasers {
		a := newAllocator(t, c, opts...)

		wg.Go(func() { errs <- a.Release(ctx, "zeta") })
	}

	wg.Wait()
	close(errs)

	for err := range errs {
		require.NoError(t, err)
	}

	recs, err := seed.Quarantined(ctx)
	require.NoError(t, err)
	require.Len(t, recordsOf(recs, "zeta"), 1)
}

// A release whose writes always conflict fails after bounded retries and
// leaves the allocation in place: never a partial or reported release.
func TestRelease_PersistentConflictFailsWithoutRelease(t *testing.T) {
	ctx := context.Background()
	base := fake.NewClientBuilder().Build()

	alpha, err := newAllocator(t, base).Allocate(ctx, Request{Tenant: "alpha"})
	require.NoError(t, err)

	c := interceptor.NewClient(base, interceptor.Funcs{
		Update: func(_ context.Context, _ client.WithWatch, obj client.Object, _ ...client.UpdateOption) error {
			return apierrors.NewConflict(configMapsResource, obj.GetName(), errors.New("always conflicting"))
		},
	})

	a, err := NewAllocator(c, c, ledgerKey, WithBackoff(wait.Backoff{Steps: 3, Duration: time.Millisecond}))
	require.NoError(t, err)

	err = a.Release(ctx, "alpha")
	require.Error(t, err)
	require.True(t, apierrors.IsConflict(err), "retries exhausted must surface the conflict, got %v", err)
	require.Equal(t, map[string]Allocation{"alpha": alpha}, readLedger(t, base))
}

// A cancelled context stops Release before it reads or writes.
func TestRelease_CancelledContext(t *testing.T) {
	c := fake.NewClientBuilder().Build()
	a := newAllocator(t, c)

	_, err := a.Allocate(context.Background(), Request{Tenant: "alpha"})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	require.ErrorIs(t, a.Release(ctx, "alpha"), context.Canceled)

	allocated, err := a.Allocated(context.Background(), "alpha")
	require.NoError(t, err)
	require.True(t, allocated)
}

// Ledgers written before quarantine existed decode unchanged; a record key
// cannot be a tenant name; malformed records are refused.
func TestDecodeLedger_QuarantineRecords(t *testing.T) {
	alloc := `{"ipv4":"100.64.0.0/22","ipv6":"fd7a:115c:a1e0:1::/64"}`
	record := `{"tenant":"alpha","ipv4":"100.64.4.0/22","ipv6":"fd7a:115c:a1e0:2::/64","releasedAt":"2026-11-14T12:00:00Z"}`

	cm := func(data map[string]string) *corev1.ConfigMap {
		return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: ledgerKey.Name}, Data: data}
	}

	t.Run("legacy ledger", func(t *testing.T) {
		l, err := decodeLedgerAll(cm(map[string]string{"alpha": alloc}))
		require.NoError(t, err)
		require.Len(t, l.allocs, 1)
		require.Empty(t, l.records)
	})

	t.Run("records are not tenant entries", func(t *testing.T) {
		entries, err := decodeLedger(cm(map[string]string{"alpha": alloc, "quarantine.alpha.0": record}))
		require.NoError(t, err)
		require.Equal(t, []string{"alpha"}, keys(entries))
	})

	for name, data := range map[string]map[string]string{
		"record not json":       {"quarantine.alpha.0": "x"},
		"record tenant differs": {"quarantine.bravo.0": record},
		"record key lacks seq":  {"quarantine.alpha": record},
		"record lacks prefix":   {"quarantine.alpha.0": `{"tenant":"alpha","ipv4":"100.64.4.0/22","releasedAt":"2026-11-14T12:00:00Z"}`},
		"record lacks time":     {"quarantine.alpha.0": `{"tenant":"alpha","ipv4":"100.64.4.0/22","ipv6":"fd7a:115c:a1e0:2::/64"}`},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := decodeLedgerAll(cm(data))
			require.ErrorIs(t, err, ErrLedgerCorrupt)
		})
	}
}

func keys(m map[string]Allocation) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}

	return out
}

// Threat model L7: a quarantine record released more than
// MaxReleasedAtSkew after the allocator's clock would withhold its slot
// indefinitely. Every allocator path refuses that ledger as corrupt, while
// a record within the skew (another replica's clock slightly ahead) is
// accepted.
func TestLedger_FutureReleasedAtIsCorrupt(t *testing.T) {
	clk := newFakeClock()
	record := func(releasedAt time.Time) string {
		value, err := encodeRecord(QuarantineRecord{
			Tenant:     "gamma",
			IPv4:       netip.MustParsePrefix("100.64.4.0/22"),
			IPv6:       netip.MustParsePrefix("fd7a:115c:a1e0:1::/64"),
			ReleasedAt: releasedAt,
		})
		require.NoError(t, err)

		return value
	}
	alpha := `{"ipv4":"100.64.0.0/22","ipv6":"fd7a:115c:a1e0::/64"}`

	newLedgerClient := func(releasedAt time.Time) client.Client {
		return fake.NewClientBuilder().WithObjects(&corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Namespace: ledgerKey.Namespace, Name: ledgerKey.Name},
			Data:       map[string]string{"alpha": alpha, "quarantine.gamma.0": record(releasedAt)},
		}).Build()
	}

	t.Run("far future", func(t *testing.T) {
		ctx := context.Background()
		a := newAllocator(t, newLedgerClient(clk.Now().Add(MaxReleasedAtSkew+time.Second)),
			WithQuarantine(time.Hour), WithClock(clk.Now))

		_, err := a.Allocate(ctx, Request{Tenant: "bravo"})
		require.ErrorIs(t, err, ErrLedgerCorrupt)
		require.ErrorIs(t, a.Release(ctx, "alpha"), ErrLedgerCorrupt)

		_, err = a.Allocated(ctx, "alpha")
		require.ErrorIs(t, err, ErrLedgerCorrupt)

		_, err = a.Quarantined(ctx)
		require.ErrorIs(t, err, ErrLedgerCorrupt)
	})

	// Security review R-05b: a replica a couple of minutes ahead (beyond
	// the old one-minute limit) no longer fails the ledger closed.
	t.Run("two minutes ahead accepted", func(t *testing.T) {
		require.Equal(t, 5*time.Minute, MaxReleasedAtSkew)

		a := newAllocator(t, newLedgerClient(clk.Now().Add(2*time.Minute)),
			WithQuarantine(time.Hour), WithClock(clk.Now))

		_, err := a.Quarantined(context.Background())
		require.NoError(t, err)
	})

	t.Run("within skew", func(t *testing.T) {
		ctx := context.Background()
		a := newAllocator(t, newLedgerClient(clk.Now().Add(MaxReleasedAtSkew)),
			WithQuarantine(time.Hour), WithClock(clk.Now))

		allocated, err := a.Allocated(ctx, "alpha")
		require.NoError(t, err)
		require.True(t, allocated)
		require.NoError(t, a.Release(ctx, "alpha"))
	})
}

// LedgerExists distinguishes a missing ledger from an empty one; the purge
// relies on it (threat model L7).
func TestLedgerExists(t *testing.T) {
	ctx := context.Background()
	c := fake.NewClientBuilder().Build()
	a := newAllocator(t, c)

	exists, err := a.LedgerExists(ctx)
	require.NoError(t, err)
	require.False(t, exists)

	allocated, err := a.Allocated(ctx, "alpha")
	require.NoError(t, err)
	require.False(t, allocated, "a missing ledger still reads as not allocated")

	_, err = a.Allocate(ctx, Request{Tenant: "alpha"})
	require.NoError(t, err)

	exists, err = a.LedgerExists(ctx)
	require.NoError(t, err)
	require.True(t, exists)
}
