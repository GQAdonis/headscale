package ipam

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Allocation errors. Both are permanent: retrying does not help.
var (
	// ErrPoolExhausted means no free slot remains in a family.
	ErrPoolExhausted = errors.New("address pool exhausted")
	// ErrPoolMismatch means the ledger was written with different pool
	// parameters than the allocator is configured with.
	ErrPoolMismatch = errors.New("address pool does not match ledger")
)

// DefaultBackoff bounds retries after resourceVersion conflicts. Tenant
// creation is rare, so a handful of jittered retries absorbs contention.
var DefaultBackoff = wait.Backoff{
	Steps:    10,
	Duration: 20 * time.Millisecond,
	Factor:   2,
	Jitter:   0.5,
	Cap:      2 * time.Second,
}

// DefaultQuarantine is how long a released prefix stays unavailable for
// reallocation (operator flag --prefix-quarantine).
const DefaultQuarantine = 720 * time.Hour

// ErrNegativeQuarantine means WithQuarantine was given a negative duration.
var ErrNegativeQuarantine = errors.New("prefix quarantine must not be negative")

const (
	labelManagedBy = "app.kubernetes.io/managed-by"
	managedByValue = "headscale-controlplane"
	labelComponent = "app.kubernetes.io/component"
	componentValue = "address-ledger"
)

// Request asks for a tenant's allocation.
type Request struct {
	// Tenant is the tenant name; it is the ledger key.
	Tenant string
	// Current is the allocation recorded in the tenant's own status, if any.
	// When the ledger has no entry for the tenant (ledger lost or recreated)
	// and Current is still free, it is re-recorded instead of handing out a
	// new prefix, so the tenant keeps its addresses.
	Current Allocation
	// Claimed holds the allocations recorded in other Tenants' statuses.
	// They are never handed out, even when absent from the ledger.
	Claimed []Allocation
}

// Allocator hands out disjoint per-tenant prefixes, persisting every
// allocation in a ConfigMap ledger before returning it.
//
// Concurrency safety comes from the API server, not from in-process locks:
// every write carries the resourceVersion that was read, so concurrent
// writers (goroutines or operator replicas) get a conflict, re-read and
// retry. Allocator is safe for concurrent use.
type Allocator struct {
	reader  client.Reader
	writer  client.Writer
	key     types.NamespacedName
	pool    Pool
	backoff wait.Backoff
	// quarantine is how long a released prefix stays unavailable; 0 makes
	// it reusable at once. Release and its enforcement in allocation land
	// with the deletion lifecycle (release-tenant-resources).
	quarantine time.Duration
}

// Option configures an Allocator.
type Option func(*Allocator)

// WithPool overrides the default pool. Intended for tests and for clusters
// that must use a different range before the first tenant exists.
func WithPool(p Pool) Option {
	return func(a *Allocator) { a.pool = p }
}

// WithBackoff overrides the conflict retry backoff.
func WithBackoff(b wait.Backoff) Option {
	return func(a *Allocator) { a.backoff = b }
}

// WithQuarantine sets how long a released prefix stays unavailable for
// reallocation; 0 disables quarantine. NewAllocator refuses a negative
// value.
func WithQuarantine(d time.Duration) Option {
	return func(a *Allocator) { a.quarantine = d }
}

// NewAllocator returns an Allocator over the ledger ConfigMap key. reader
// should be uncached (for example manager.GetAPIReader()) so reads are
// fresh; stale reads are still safe because writes are conditional.
func NewAllocator(reader client.Reader, writer client.Writer, key types.NamespacedName, opts ...Option) (*Allocator, error) {
	a := &Allocator{
		reader:     reader,
		writer:     writer,
		key:        key,
		pool:       DefaultPool(),
		backoff:    DefaultBackoff,
		quarantine: DefaultQuarantine,
	}
	for _, opt := range opts {
		opt(a)
	}

	if key.Name == "" || key.Namespace == "" {
		return nil, fmt.Errorf("ledger ConfigMap key %q is incomplete", key)
	}

	if err := a.pool.Validate(); err != nil {
		return nil, err
	}

	if a.quarantine < 0 {
		return nil, fmt.Errorf("%w: %s", ErrNegativeQuarantine, a.quarantine)
	}

	return a, nil
}

// Pool returns the allocator's pool.
func (a *Allocator) Pool() Pool {
	return a.pool
}

// Quarantine returns how long a released prefix stays unavailable.
func (a *Allocator) Quarantine() time.Duration {
	return a.quarantine
}

// Allocate returns the tenant's allocation, recording a new one in the
// ledger when the tenant has none. An existing ledger entry is always
// reused, which makes Allocate idempotent across reconciles and restarts.
func (a *Allocator) Allocate(ctx context.Context, req Request) (Allocation, error) {
	var result Allocation

	err := retry.OnError(a.backoff, isRetryable, func() error {
		alloc, err := a.tryAllocate(ctx, req)
		if err != nil {
			return err
		}

		result = alloc

		return nil
	})
	if err != nil {
		return Allocation{}, fmt.Errorf("allocate prefixes for tenant %q: %w", req.Tenant, err)
	}

	return result, nil
}

// isRetryable reports write races: a conflicting update, or a concurrent
// creation of the ledger itself.
func isRetryable(err error) bool {
	return apierrors.IsConflict(err) || apierrors.IsAlreadyExists(err)
}

func (a *Allocator) tryAllocate(ctx context.Context, req Request) (Allocation, error) {
	if err := ctx.Err(); err != nil {
		return Allocation{}, err
	}

	cm := &corev1.ConfigMap{}
	exists := true

	err := a.reader.Get(ctx, a.key, cm)
	switch {
	case apierrors.IsNotFound(err):
		exists = false
		cm = a.newLedger()
	case err != nil:
		return Allocation{}, fmt.Errorf("read ledger %s: %w", a.key, err)
	}

	if fp, ok := cm.Annotations[AnnotationPool]; ok && fp != a.pool.Fingerprint() {
		return Allocation{}, fmt.Errorf("%w: ledger has %q, operator has %q", ErrPoolMismatch, fp, a.pool.Fingerprint())
	}

	entries, err := decodeLedger(cm)
	if err != nil {
		return Allocation{}, err
	}

	if alloc, ok := entries[req.Tenant]; ok {
		return alloc, nil
	}

	alloc, err := a.choose(req, entries)
	if err != nil {
		return Allocation{}, err
	}

	value, err := encodeAllocation(alloc)
	if err != nil {
		return Allocation{}, err
	}

	// Never mutate the object returned by the reader: it may be shared with
	// a cache. Work on a copy.
	cm = cm.DeepCopy()
	if cm.Annotations == nil {
		cm.Annotations = map[string]string{}
	}

	cm.Annotations[AnnotationPool] = a.pool.Fingerprint()
	cm.Data = maps.Clone(cm.Data)

	if cm.Data == nil {
		cm.Data = map[string]string{}
	}

	cm.Data[req.Tenant] = value

	if exists {
		// Update sends cm.ResourceVersion; a concurrent writer causes 409.
		err = a.writer.Update(ctx, cm)
	} else {
		err = a.writer.Create(ctx, cm)
	}

	if err != nil {
		return Allocation{}, fmt.Errorf("write ledger %s: %w", a.key, err)
	}

	return alloc, nil
}

func (a *Allocator) newLedger() *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      a.key.Name,
			Namespace: a.key.Namespace,
			Labels: map[string]string{
				labelManagedBy: managedByValue,
				labelComponent: componentValue,
			},
			Annotations: map[string]string{AnnotationPool: a.pool.Fingerprint()},
		},
	}
}

// choose picks a free IPv4 and IPv6 slot for req.Tenant, preferring the
// tenant's current status values when they are still free.
func (a *Allocator) choose(req Request, entries map[string]Allocation) (Allocation, error) {
	used := append([]netip.Prefix(nil), a.pool.Reserved...)
	for tenant, alloc := range entries {
		if tenant != req.Tenant {
			used = append(used, alloc.prefixes()...)
		}
	}

	for _, alloc := range req.Claimed {
		used = append(used, alloc.prefixes()...)
	}

	v4, err := pick(a.pool.IPv4, req.Current.IPv4, used)
	if err != nil {
		return Allocation{}, fmt.Errorf("IPv4: %w", err)
	}

	v6, err := pick(a.pool.IPv6, req.Current.IPv6, used)
	if err != nil {
		return Allocation{}, fmt.Errorf("IPv6: %w", err)
	}

	return Allocation{IPv4: v4, IPv6: v6}, nil
}

// pick returns preferred when it is exactly one free slot of f, otherwise
// the lowest free slot.
func pick(f Family, preferred netip.Prefix, used []netip.Prefix) (netip.Prefix, error) {
	taken := make([]bool, f.Slots())

	for _, p := range used {
		lo, hi, ok := f.overlapping(p)
		if !ok {
			continue
		}

		for i := lo; i < hi; i++ {
			taken[i] = true
		}
	}

	if preferred.IsValid() {
		if i, ok := f.slotIndex(preferred); ok && !taken[i] {
			return f.Slot(i), nil
		}
	}

	for i, isTaken := range taken {
		if !isTaken {
			return f.Slot(i), nil
		}
	}

	return netip.Prefix{}, fmt.Errorf("%w: no free /%d in %s", ErrPoolExhausted, f.SlotBits, f.Prefix)
}
