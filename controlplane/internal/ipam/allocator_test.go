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
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

var ledgerKey = types.NamespacedName{Namespace: "controlplane-system", Name: "tenant-address-ledger"}

// testBackoff retries generously and quickly so heavy contention in tests
// always converges.
var testBackoff = wait.Backoff{Steps: 500, Duration: time.Millisecond, Factor: 1, Jitter: 1}

var configMapsResource = schema.GroupResource{Resource: "configmaps"}

func newAllocator(t *testing.T, c client.Client, opts ...Option) *Allocator {
	t.Helper()

	opts = append([]Option{WithBackoff(testBackoff)}, opts...)
	a, err := NewAllocator(c, c, ledgerKey, opts...)
	require.NoError(t, err)

	return a
}

// smallPool has two slots per family and nothing reserved.
func smallPool() Pool {
	return Pool{
		IPv4: Family{Prefix: netip.MustParsePrefix("100.64.0.0/21"), SlotBits: 22},
		IPv6: Family{Prefix: netip.MustParsePrefix("fd7a:115c:a1e0::/63"), SlotBits: 64},
	}
}

func readLedger(t *testing.T, c client.Client) map[string]Allocation {
	t.Helper()

	cm := &corev1.ConfigMap{}
	require.NoError(t, c.Get(context.Background(), ledgerKey, cm))

	entries, err := decodeLedger(cm)
	require.NoError(t, err)

	return entries
}

func TestAllocateRecordsAndReuses(t *testing.T) {
	ctx := context.Background()
	c := fake.NewClientBuilder().Build()
	a := newAllocator(t, c)

	first, err := a.Allocate(ctx, Request{Tenant: "alpha"})
	require.NoError(t, err)
	require.Equal(t, "100.64.0.0/22", first.IPv4.String())
	require.Equal(t, "fd7a:115c:a1e0:1::/64", first.IPv6.String(), "v6 slot 0 holds the reserved service IP")

	again, err := a.Allocate(ctx, Request{Tenant: "alpha"})
	require.NoError(t, err)
	require.Equal(t, first, again, "re-reconcile must reuse the ledger entry")

	// A fresh allocator models an operator restart: no in-memory state.
	restarted := newAllocator(t, c)
	afterRestart, err := restarted.Allocate(ctx, Request{Tenant: "alpha"})
	require.NoError(t, err)
	require.Equal(t, first, afterRestart, "allocation must be stable across restart")

	second, err := a.Allocate(ctx, Request{Tenant: "bravo"})
	require.NoError(t, err)
	require.Equal(t, "100.64.4.0/22", second.IPv4.String())

	ledger := readLedger(t, c)
	require.Len(t, ledger, 2)
	require.NoError(t, CheckDisjoint(ledger))

	cm := &corev1.ConfigMap{}
	require.NoError(t, c.Get(ctx, ledgerKey, cm))
	require.Equal(t, DefaultPool().Fingerprint(), cm.Annotations[AnnotationPool])
}

func TestPickSkipsReservedSlots(t *testing.T) {
	pool := DefaultPool()

	reservedV4 := map[string]bool{
		"100.100.100.0/22": true, // contains 100.100.100.100
		"100.115.92.0/22":  true, // contains 100.115.92.0/23
	}

	used := append([]netip.Prefix(nil), pool.Reserved...)
	seen := map[netip.Prefix]bool{}

	for range pool.IPv4.Slots() - len(reservedV4) {
		p, err := pick(pool.IPv4, netip.Prefix{}, used)
		require.NoError(t, err)
		require.False(t, reservedV4[p.String()], "reserved slot %s handed out", p)
		require.False(t, seen[p], "slot %s handed out twice", p)

		seen[p] = true
		used = append(used, p)
	}

	_, err := pick(pool.IPv4, netip.Prefix{}, used)
	require.ErrorIs(t, err, ErrPoolExhausted)

	v6, err := pick(pool.IPv6, netip.Prefix{}, pool.Reserved)
	require.NoError(t, err)
	require.Equal(t, "fd7a:115c:a1e0:1::/64", v6.String(), "v6 slot 0 holds fd7a:115c:a1e0::53")

	// A preferred prefix on a reserved slot is not honoured.
	p, err := pick(pool.IPv4, netip.MustParsePrefix("100.115.92.0/22"), pool.Reserved)
	require.NoError(t, err)
	require.Equal(t, "100.64.0.0/22", p.String())
}

func TestConcurrentAllocationIsDisjoint(t *testing.T) {
	ctx := context.Background()
	c := fake.NewClientBuilder().Build()

	const tenants = 32

	results := make(map[string]Allocation, tenants)

	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)

	errs := make(chan error, tenants)

	// Each goroutine has its own allocator, like separate reconcile workers
	// or operator replicas sharing one ledger.
	allocators := make([]*Allocator, tenants)
	for i := range allocators {
		allocators[i] = newAllocator(t, c)
	}

	for i, a := range allocators {
		wg.Go(func() {
			name := fmt.Sprintf("tenant-%02d", i)

			alloc, err := a.Allocate(ctx, Request{Tenant: name})
			if err != nil {
				errs <- err

				return
			}

			mu.Lock()
			results[name] = alloc
			mu.Unlock()
		})
	}

	wg.Wait()
	close(errs)

	for err := range errs {
		require.NoError(t, err)
	}

	require.Len(t, results, tenants)
	require.NoError(t, CheckDisjoint(results))
	require.Equal(t, results, readLedger(t, c), "every returned allocation must be the recorded one")
}

func TestInjectedConflictsStillDisjoint(t *testing.T) {
	ctx := context.Background()

	var updates, creates, injected atomic.Int64

	c := fake.NewClientBuilder().WithInterceptorFuncs(interceptor.Funcs{
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			if _, ok := obj.(*corev1.ConfigMap); ok && updates.Add(1)%2 == 1 {
				injected.Add(1)

				return apierrors.NewConflict(configMapsResource, obj.GetName(), errors.New("injected conflict"))
			}

			return c.Update(ctx, obj, opts...)
		},
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if _, ok := obj.(*corev1.ConfigMap); ok && creates.Add(1) == 1 {
				injected.Add(1)

				return apierrors.NewAlreadyExists(configMapsResource, obj.GetName())
			}

			return c.Create(ctx, obj, opts...)
		},
	}).Build()

	const tenants = 16

	results := make(map[string]Allocation, tenants)

	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)

	errs := make(chan error, tenants)

	allocators := make([]*Allocator, tenants)
	for i := range allocators {
		allocators[i] = newAllocator(t, c)
	}

	for i, a := range allocators {
		wg.Go(func() {
			name := fmt.Sprintf("tenant-%02d", i)

			alloc, err := a.Allocate(ctx, Request{Tenant: name})
			if err != nil {
				errs <- err

				return
			}

			mu.Lock()
			results[name] = alloc
			mu.Unlock()
		})
	}

	wg.Wait()
	close(errs)

	for err := range errs {
		require.NoError(t, err)
	}

	require.Positive(t, injected.Load(), "test must actually inject conflicts")
	require.Len(t, results, tenants)
	require.NoError(t, CheckDisjoint(results))
	require.Equal(t, results, readLedger(t, c))
}

func TestPersistentConflictFailsWithoutDuplicate(t *testing.T) {
	ctx := context.Background()

	base := fake.NewClientBuilder().Build()
	seed := newAllocator(t, base)
	alpha, err := seed.Allocate(ctx, Request{Tenant: "alpha"})
	require.NoError(t, err)

	c := interceptor.NewClient(base, interceptor.Funcs{
		Update: func(_ context.Context, _ client.WithWatch, obj client.Object, _ ...client.UpdateOption) error {
			return apierrors.NewConflict(configMapsResource, obj.GetName(), errors.New("always conflicting"))
		},
	})

	a, err := NewAllocator(c, c, ledgerKey, WithBackoff(wait.Backoff{Steps: 3, Duration: time.Millisecond}))
	require.NoError(t, err)

	_, err = a.Allocate(ctx, Request{Tenant: "bravo"})
	require.Error(t, err)
	require.True(t, apierrors.IsConflict(err), "retries exhausted must surface the conflict, got %v", err)

	ledger := readLedger(t, base)
	require.Equal(t, map[string]Allocation{"alpha": alpha}, ledger, "a failed write must not record anything")
}

func TestPoolExhaustion(t *testing.T) {
	ctx := context.Background()
	c := fake.NewClientBuilder().Build()
	a := newAllocator(t, c, WithPool(smallPool()))

	first, err := a.Allocate(ctx, Request{Tenant: "alpha"})
	require.NoError(t, err)

	second, err := a.Allocate(ctx, Request{Tenant: "bravo"})
	require.NoError(t, err)

	_, err = a.Allocate(ctx, Request{Tenant: "charlie"})
	require.ErrorIs(t, err, ErrPoolExhausted)

	ledger := readLedger(t, c)
	require.Equal(t, map[string]Allocation{"alpha": first, "bravo": second}, ledger,
		"exhaustion must not record or reuse a prefix")

	// Existing tenants still resolve after exhaustion.
	again, err := a.Allocate(ctx, Request{Tenant: "alpha"})
	require.NoError(t, err)
	require.Equal(t, first, again)
}

func TestClaimedPrefixesAreNeverHandedOut(t *testing.T) {
	ctx := context.Background()
	c := fake.NewClientBuilder().Build()
	a := newAllocator(t, c, WithPool(smallPool()))

	// Tenant "ghost" holds slot 0 in its status but the ledger lost it.
	claimed := Allocation{
		IPv4: netip.MustParsePrefix("100.64.0.0/22"),
		IPv6: netip.MustParsePrefix("fd7a:115c:a1e0::/64"),
	}

	got, err := a.Allocate(ctx, Request{Tenant: "alpha", Claimed: []Allocation{claimed}})
	require.NoError(t, err)
	require.Equal(t, "100.64.4.0/22", got.IPv4.String())
	require.Equal(t, "fd7a:115c:a1e0:1::/64", got.IPv6.String())

	_, err = a.Allocate(ctx, Request{Tenant: "bravo", Claimed: []Allocation{claimed}})
	require.ErrorIs(t, err, ErrPoolExhausted)
}

func TestCurrentStatusIsAdoptedAfterLedgerLoss(t *testing.T) {
	ctx := context.Background()
	c := fake.NewClientBuilder().Build()
	a := newAllocator(t, c)

	current := Allocation{
		IPv4: netip.MustParsePrefix("100.64.40.0/22"),
		IPv6: netip.MustParsePrefix("fd7a:115c:a1e0:a::/64"),
	}

	got, err := a.Allocate(ctx, Request{Tenant: "alpha", Current: current})
	require.NoError(t, err)
	require.Equal(t, current, got)
	require.Equal(t, map[string]Allocation{"alpha": current}, readLedger(t, c))
}

func TestCurrentStatusNotAdoptedWhenTaken(t *testing.T) {
	ctx := context.Background()
	c := fake.NewClientBuilder().Build()
	a := newAllocator(t, c)

	bravo, err := a.Allocate(ctx, Request{Tenant: "bravo"})
	require.NoError(t, err)

	got, err := a.Allocate(ctx, Request{Tenant: "alpha", Current: bravo})
	require.NoError(t, err)
	require.NotEqual(t, bravo.IPv4, got.IPv4)
	require.NotEqual(t, bravo.IPv6, got.IPv6)
	require.NoError(t, CheckDisjoint(readLedger(t, c)))
}

func TestPoolMismatchIsRefused(t *testing.T) {
	ctx := context.Background()
	c := fake.NewClientBuilder().Build()

	_, err := newAllocator(t, c).Allocate(ctx, Request{Tenant: "alpha"})
	require.NoError(t, err)

	_, err = newAllocator(t, c, WithPool(smallPool())).Allocate(ctx, Request{Tenant: "bravo"})
	require.ErrorIs(t, err, ErrPoolMismatch)
}

func TestCorruptLedgerIsRefused(t *testing.T) {
	ctx := context.Background()
	c := fake.NewClientBuilder().WithObjects(&corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: ledgerKey.Name, Namespace: ledgerKey.Namespace},
		Data:       map[string]string{"alpha": "not json"},
	}).Build()

	_, err := newAllocator(t, c).Allocate(ctx, Request{Tenant: "bravo"})
	require.ErrorIs(t, err, ErrLedgerCorrupt)
}

func TestNewAllocatorValidates(t *testing.T) {
	c := fake.NewClientBuilder().Build()

	_, err := NewAllocator(c, c, types.NamespacedName{Name: "x"})
	require.Error(t, err)

	_, err = NewAllocator(c, c, ledgerKey, WithPool(Pool{}))
	require.ErrorIs(t, err, ErrInvalidPool)
}

// extend-tenant-lifecycle-api 2.1: --prefix-quarantine reaches the
// allocator; 0 is accepted (no quarantine) and a negative value is refused.
func TestNewAllocatorQuarantine(t *testing.T) {
	c := fake.NewClientBuilder().Build()

	a, err := NewAllocator(c, c, ledgerKey)
	require.NoError(t, err)
	require.Equal(t, DefaultQuarantine, a.Quarantine())
	require.Equal(t, 720*time.Hour, DefaultQuarantine)

	a, err = NewAllocator(c, c, ledgerKey, WithQuarantine(0))
	require.NoError(t, err)
	require.Zero(t, a.Quarantine())

	a, err = NewAllocator(c, c, ledgerKey, WithQuarantine(time.Hour))
	require.NoError(t, err)
	require.Equal(t, time.Hour, a.Quarantine())

	_, err = NewAllocator(c, c, ledgerKey, WithQuarantine(-time.Hour))
	require.ErrorIs(t, err, ErrNegativeQuarantine)
}

func TestCheckDisjoint(t *testing.T) {
	a := Allocation{
		IPv4: netip.MustParsePrefix("100.64.0.0/22"),
		IPv6: netip.MustParsePrefix("fd7a:115c:a1e0:1::/64"),
	}
	b := Allocation{
		IPv4: netip.MustParsePrefix("100.64.4.0/22"),
		IPv6: netip.MustParsePrefix("fd7a:115c:a1e0:2::/64"),
	}

	require.NoError(t, CheckDisjoint(map[string]Allocation{"a": a, "b": b}))

	t.Run("duplicate ipv4 detected", func(t *testing.T) {
		dup := b
		dup.IPv4 = a.IPv4
		require.ErrorIs(t, CheckDisjoint(map[string]Allocation{"a": a, "b": dup}), ErrOverlap)
	})

	t.Run("nested ipv6 detected", func(t *testing.T) {
		dup := b
		dup.IPv6 = netip.MustParsePrefix("fd7a:115c:a1e0::/48")
		require.ErrorIs(t, CheckDisjoint(map[string]Allocation{"a": a, "b": dup}), ErrOverlap)
	})
}
