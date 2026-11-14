package ipam

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/util/retry"
)

// Release moves the tenant's current allocation (IPv4 and IPv6 together)
// into a quarantine record {prefixes, releasedAt} in the ledger ConfigMap,
// in one conditional (resourceVersion) write: the allocation is removed and
// the record added together, so neither family is ever released alone.
// Records that expired are pruned in the same write.
//
// It is idempotent. With no allocation for the tenant (never allocated, or
// already released) it returns nil without writing. A conflicting write is
// retried with a fresh read, like Allocate, and that re-check is the guard
// that keeps racing releasers (two reconcilers, or a leader change) to one
// record: the loser sees the allocation gone and does nothing.
func (a *Allocator) Release(ctx context.Context, tenant string) error {
	// seen survives conflict retries; only the guard-disabled test hook
	// reads it.
	var seen Allocation

	err := retry.OnError(a.backoff, isRetryable, func() error {
		return a.tryRelease(ctx, tenant, &seen)
	})
	if err != nil {
		return fmt.Errorf("release prefixes of tenant %q: %w", tenant, err)
	}

	return nil
}

func (a *Allocator) tryRelease(ctx context.Context, tenant string, seen *Allocation) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	cm, found, err := a.getLedger(ctx)
	if err != nil || !found {
		return err
	}

	l, err := a.decode(cm)
	if err != nil {
		return err
	}

	alloc, ok := l.allocs[tenant]

	switch {
	case ok:
		*seen = alloc
	case a.isReleaseGuardDisabled && !seen.IsZero():
		// LC-7 negative control: trust the read from before the conflict.
		alloc = *seen
	default:
		return nil
	}

	now := a.now()

	value, err := encodeRecord(QuarantineRecord{
		Tenant:     tenant,
		IPv4:       alloc.IPv4,
		IPv6:       alloc.IPv6,
		ReleasedAt: now.UTC(),
	})
	if err != nil {
		return err
	}

	// Never mutate the object returned by the reader; work on a copy.
	cm = cm.DeepCopy()
	cm.Data = maps.Clone(cm.Data)

	if cm.Data == nil {
		cm.Data = map[string]string{}
	}

	pruneExpired(cm.Data, l.records, now, a.quarantine)
	delete(cm.Data, tenant)
	cm.Data[nextQuarantineKey(tenant, cm.Data)] = value

	// Update sends cm.ResourceVersion; a concurrent writer causes 409.
	if err := a.writer.Update(ctx, cm); err != nil {
		return fmt.Errorf("write ledger %s: %w", a.key, err)
	}

	return nil
}

// Allocated reports whether the tenant still holds an allocation in the
// ledger. A missing ledger holds none; callers for which a missing ledger
// means lost state (the purge, while a Tenant still lists prefixes) check
// LedgerExists.
func (a *Allocator) Allocated(ctx context.Context, tenant string) (bool, error) {
	l, err := a.readLedger(ctx)
	if err != nil {
		return false, err
	}

	_, ok := l.allocs[tenant]

	return ok, nil
}

// LedgerExists reports whether the ledger ConfigMap exists. A ledger that
// vanished takes every allocation and quarantine record with it, so the
// purge treats its absence as an error while the Tenant still lists
// prefixes (threat model L7) rather than as "nothing allocated".
func (a *Allocator) LedgerExists(ctx context.Context) (bool, error) {
	_, found, err := a.getLedger(ctx)

	return found, err
}

// Quarantined returns every quarantine record in the ledger, expired ones
// not yet pruned included, ordered by tenant and then release time. Tests
// and the e2e harness use it as evidence.
func (a *Allocator) Quarantined(ctx context.Context) ([]QuarantineRecord, error) {
	l, err := a.readLedger(ctx)
	if err != nil {
		return nil, err
	}

	out := slices.Collect(maps.Values(l.records))
	slices.SortFunc(out, func(x, y QuarantineRecord) int {
		if c := strings.Compare(x.Tenant, y.Tenant); c != 0 {
			return c
		}

		return x.ReleasedAt.Compare(y.ReleasedAt)
	})

	return out, nil
}

// getLedger reads the ledger ConfigMap; found is false when it does not
// exist.
func (a *Allocator) getLedger(ctx context.Context) (cm *corev1.ConfigMap, found bool, err error) {
	cm = &corev1.ConfigMap{}

	err = a.reader.Get(ctx, a.key, cm)
	switch {
	case apierrors.IsNotFound(err):
		return nil, false, nil
	case err != nil:
		return nil, false, fmt.Errorf("read ledger %s: %w", a.key, err)
	}

	return cm, true, nil
}

// readLedger reads and decodes the ledger; a missing ledger is empty.
func (a *Allocator) readLedger(ctx context.Context) (ledger, error) {
	cm, found, err := a.getLedger(ctx)
	if err != nil {
		return ledger{}, err
	}

	if !found {
		return ledger{allocs: map[string]Allocation{}, records: map[string]QuarantineRecord{}}, nil
	}

	return a.decode(cm)
}

// decode decodes the ledger and refuses quarantine records released
// implausibly far in the future by this allocator's clock (threat model
// L7): such a record would withhold its prefixes indefinitely. Every read
// the allocator acts on goes through it.
func (a *Allocator) decode(cm *corev1.ConfigMap) (ledger, error) {
	l, err := decodeLedgerAll(cm)
	if err != nil {
		return ledger{}, err
	}

	if err := checkReleaseTimes(l, a.now()); err != nil {
		return ledger{}, err
	}

	return l, nil
}
