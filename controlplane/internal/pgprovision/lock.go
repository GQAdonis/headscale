package pgprovision

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Bounds on the provisioning advisory lock wait (W-13). Every transaction
// that takes the lock first runs SET LOCAL lock_timeout, so the wait ends
// with SQLSTATE 55P03 (ErrCapacityLockBusy) instead of blocking the
// reconcile worker.
const (
	// DefaultLockWait bounds the lock wait when the reconcile context has
	// no deadline, and caps it when the deadline is further away.
	DefaultLockWait = 10 * time.Second
	// lockWaitMargin is kept between the server-side lock_timeout and the
	// client-side context deadline, so the server reports the timeout
	// (55P03) before pgx cancels the statement.
	lockWaitMargin = 250 * time.Millisecond
	// minLockWait is the smallest lock_timeout ever set. A context with
	// less time left than this still gets one short attempt; the statement
	// then fails on the context deadline, which is reported as lock-busy.
	minLockWait = 50 * time.Millisecond

	// rollbackTimeout bounds ROLLBACK on a context detached from the
	// (possibly cancelled) reconcile context (W-16).
	rollbackTimeout = 5 * time.Second
)

// Bounded retry of a concurrent catalog update (D-01). Under the
// provisioning lock two provisioners never revoke at the same time, but an
// operator or another tool may still update the same pg_database tuple.
const (
	maxRestrictAttempts  = 4
	restrictRetryBackoff = 100 * time.Millisecond
)

// sqlStateInternalError carries "tuple concurrently updated".
const sqlStateInternalError = "XX000"

// lockWaitBound returns the lock_timeout for one lock acquisition: the time
// left before ctx's deadline less lockWaitMargin, capped at def, and never
// below minLockWait. Without a deadline it is def. A def of zero or less
// means DefaultLockWait.
func lockWaitBound(ctx context.Context, def time.Duration) time.Duration {
	if def <= 0 {
		def = DefaultLockWait
	}

	deadline, ok := ctx.Deadline()
	if !ok {
		return def
	}

	return max(min(time.Until(deadline)-lockWaitMargin, def), minLockWait)
}

// setLockTimeoutSQL sets lock_timeout for the current transaction. wait is
// a computed duration formatted with %d (milliseconds), never user text;
// SET cannot take bind parameters.
func setLockTimeoutSQL(wait time.Duration) string {
	return fmt.Sprintf("SET LOCAL lock_timeout = %d", max(wait.Milliseconds(), 1))
}

// setSessionLockTimeoutSQL sets lock_timeout for the rest of the session,
// formatted like setLockTimeoutSQL.
func setSessionLockTimeoutSQL(wait time.Duration) string {
	return fmt.Sprintf("SET lock_timeout = %d", max(wait.Milliseconds(), 1))
}

// acquireProvisioningLock bounds the wait with SET LOCAL lock_timeout and
// then takes the server-wide provisioning advisory lock for the current
// transaction. A wait that hits the bound, server side (55P03) or client
// side (context deadline), returns ErrCapacityLockBusy: a transient error
// the caller retries; it is never success.
func acquireProvisioningLock(ctx context.Context, c conn, def time.Duration) error {
	wait := lockWaitBound(ctx, def)

	return takeLock(ctx, c, wait, setLockTimeoutSQL(wait), capacityLockSQL)
}

// acquireSessionProvisioningLock takes the same provisioning advisory lock
// at session level, for work that cannot run in a transaction (DROP
// DATABASE). It bounds the wait like acquireProvisioningLock, but with a
// session-level lock_timeout, which then also bounds every lock the
// session's later statements wait for. The returned release unlocks on a
// context detached from ctx with its own bound; closing the connection
// releases the lock as well, so a failed unlock is not reported.
func acquireSessionProvisioningLock(ctx context.Context, c conn, def time.Duration) (release func(), err error) {
	wait := lockWaitBound(ctx, def)

	if err := takeLock(ctx, c, wait, setSessionLockTimeoutSQL(wait), sessionLockSQL); err != nil {
		return nil, err
	}

	release = func() {
		unlockCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackTimeout)
		defer cancel()

		_, _ = c.Exec(unlockCtx, sessionUnlockSQL)
	}

	return release, nil
}

// takeLock runs setTimeout and then lockSQL, classifying a bounded wait
// that expired as ErrCapacityLockBusy.
func takeLock(ctx context.Context, c conn, wait time.Duration, setTimeout, lockSQL string) error {
	if _, err := c.Exec(ctx, setTimeout); err != nil {
		return fmt.Errorf("bound provisioning lock wait: %w", err)
	}

	_, err := c.Exec(ctx, lockSQL)

	switch {
	case err == nil:
		return nil
	case hasSQLState(err, sqlStateLockNotAvailable), errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("%w: waited at most %s: %w", ErrCapacityLockBusy, wait, err)
	default:
		return fmt.Errorf("acquire provisioning lock: %w", err)
	}
}

// lockedTx runs fn in one transaction that holds the provisioning lock,
// taken once and never nested. fn returns commit=false to roll back
// without an error. Any path that does not commit rolls back on a context
// detached from ctx with its own bound, so a cancelled reconcile neither
// skips nor blocks the rollback (W-16). A failed ROLLBACK leaves the
// connection unusable; the next statement on it fails and Ensure discards
// the connection, so the rollback error itself adds nothing.
func lockedTx(ctx context.Context, c conn, lockWait time.Duration, fn func() (commit bool, err error)) (committed bool, err error) {
	if _, err := c.Exec(ctx, "BEGIN"); err != nil {
		return false, fmt.Errorf("begin: %w", err)
	}

	defer func() {
		if !committed {
			rollback(ctx, c)
		}
	}()

	if err := acquireProvisioningLock(ctx, c, lockWait); err != nil {
		return false, err
	}

	commit, err := fn()
	if err != nil || !commit {
		return false, err
	}

	if _, err := c.Exec(ctx, "COMMIT"); err != nil {
		return false, fmt.Errorf("commit: %w", err)
	}

	return true, nil
}

// rollback runs ROLLBACK on a context detached from ctx and bounded by
// rollbackTimeout.
func rollback(ctx context.Context, c conn) {
	rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), rollbackTimeout)
	defer cancel()

	_, _ = c.Exec(rollbackCtx, "ROLLBACK")
}

// sleepCtx waits for d or until ctx is done.
func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
