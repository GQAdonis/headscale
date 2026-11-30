package pgprovision

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/go-logr/logr/funcr"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

// W-13: the lock_timeout comes from the reconcile deadline, falls back to
// the default without one, and is capped by the default.
func TestLockWaitBound(t *testing.T) {
	t.Run("no deadline uses the default", func(t *testing.T) {
		require.Equal(t, 3*time.Second, lockWaitBound(context.Background(), 3*time.Second))
	})

	t.Run("non-positive default means DefaultLockWait", func(t *testing.T) {
		require.Equal(t, DefaultLockWait, lockWaitBound(context.Background(), 0))
		require.Equal(t, DefaultLockWait, lockWaitBound(context.Background(), -time.Second))
	})

	t.Run("deadline bounds the wait below the time left", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()

		got := lockWaitBound(ctx, DefaultLockWait)
		require.LessOrEqual(t, got, 2*time.Second-lockWaitMargin)
		require.Greater(t, got, time.Second)
	})

	t.Run("distant deadline is capped by the default", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
		defer cancel()

		require.Equal(t, DefaultLockWait, lockWaitBound(ctx, DefaultLockWait))
	})

	t.Run("nearly expired deadline still gets a positive bound", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
		defer cancel()

		require.Equal(t, minLockWait, lockWaitBound(ctx, DefaultLockWait))
	})
}

func TestSetLockTimeoutSQL(t *testing.T) {
	require.Equal(t, "SET LOCAL lock_timeout = 1500", setLockTimeoutSQL(1500*time.Millisecond))
	require.Equal(t, "SET LOCAL lock_timeout = 1", setLockTimeoutSQL(0), "zero would disable the timeout")
}

// setLockTimeoutValues returns the millisecond values of every SET LOCAL
// lock_timeout statement.
func setLockTimeoutValues(t *testing.T, stmts []string) []int {
	t.Helper()

	var out []int

	for _, sql := range stmts {
		if v, ok := strings.CutPrefix(sql, "SET LOCAL lock_timeout = "); ok {
			ms, err := strconv.Atoi(v)
			require.NoError(t, err, sql)

			out = append(out, ms)
		}
	}

	return out
}

// W-13: every transaction bounds lock_timeout before it takes the advisory
// lock, by the reconcile deadline.
func TestEnsure_LockTimeoutSetBeforeEveryLock(t *testing.T) {
	fc := newFakeConn()
	p := newTestProvisioner(t, fc.dialer())

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	require.NoError(t, p.Ensure(ctx, "hs_alpha", GeneratePassword(), testOwnerUID))

	txs := transactions(fc.stmts)
	require.Len(t, txs, 2, "role creation and connect restriction: %v", fc.stmts)

	for _, tx := range txs {
		require.Equal(t, []string{"BEGIN", "SET", "LOCK"}, tx[:3], "lock_timeout is set before the lock: %v", tx)
	}

	values := setLockTimeoutValues(t, fc.stmts)
	require.Len(t, values, 2)

	for _, ms := range values {
		require.Positive(t, ms)
		require.LessOrEqual(t, ms, int((2*time.Second - lockWaitMargin).Milliseconds()))
	}
}

// W-13 "Deadline-free context still bounded": without a deadline the
// configured default is used.
func TestEnsure_LockTimeoutDefaultWithoutDeadline(t *testing.T) {
	fc := newFakeConn()
	p := newTestProvisioner(t, fc.dialer())
	p.lockWait = 1200 * time.Millisecond

	require.NoError(t, p.Ensure(context.Background(), "hs_alpha", GeneratePassword(), testOwnerUID))
	require.Equal(t, []int{1200, 1200}, setLockTimeoutValues(t, fc.stmts))
}

// W-13: a client-side deadline during the lock wait is lock-busy too, not
// a permanent refusal and never success.
func TestEnsure_LockWaitContextDeadlineIsLockBusy(t *testing.T) {
	fc := newFakeConn()
	fc.lockErr = context.DeadlineExceeded
	p := newTestProvisioner(t, fc.dialer())

	err := p.Ensure(context.Background(), "hs_alpha", GeneratePassword(), testOwnerUID)
	require.ErrorIs(t, err, ErrCapacityLockBusy)
	require.False(t, fc.executed("CREATE ROLE"))
	require.False(t, fc.executed("CREATE DATABASE"))
}

// W-13 on an existing tenant: the restriction transaction is bounded too.
func TestEnsure_RestrictLockBusyOnExistingTenant(t *testing.T) {
	fc := newFakeConn()
	fc.roleExists, fc.roleConnLimit, fc.roleComment = true, DefaultConnectionLimit, OwnerComment(testOwnerUID)
	fc.dbExists, fc.dbOwner, fc.dbComment = true, "hs_alpha", OwnerComment(testOwnerUID)
	fc.lockErr = &pgconn.PgError{Code: sqlStateLockNotAvailable, Message: "canceling statement due to lock timeout"}
	p := newTestProvisioner(t, fc.dialer())

	err := p.Ensure(context.Background(), "hs_alpha", GeneratePassword(), testOwnerUID)
	require.ErrorIs(t, err, ErrCapacityLockBusy)
	require.Equal(t, [][]string{{"BEGIN", "SET", "LOCK", "ROLLBACK"}}, transactions(fc.stmts))
	require.False(t, fc.executed("REVOKE"), "nothing is revoked without the lock")
}

// D-01: REVOKE ... FROM PUBLIC runs inside the transaction that holds the
// provisioning lock.
func TestEnsure_PublicRevokeSerializedUnderLock(t *testing.T) {
	fc := newFakeConn()
	p := newTestProvisioner(t, fc.dialer())

	require.NoError(t, p.Ensure(context.Background(), "hs_alpha", GeneratePassword(), testOwnerUID))

	txs := transactions(fc.stmts)
	require.Len(t, txs, 2, fc.stmts)
	require.Equal(t, []string{"BEGIN", "SET", "LOCK", "REVOKE", "GRANT", "ACL?", "COMMIT"}, txs[1], fc.stmts)

	// No REVOKE ever runs outside a transaction.
	inTx := false

	for _, sql := range fc.stmts {
		switch stmtKind(sql) {
		case "BEGIN":
			inTx = true
		case "COMMIT", "ROLLBACK":
			inTx = false
		case "REVOKE":
			require.True(t, inTx, "%s ran outside the locked transaction", sql)
		}
	}
}

// captureLogs returns a context carrying a logger that records every
// message, and the recorded messages.
func captureLogs() (context.Context, func() []string) {
	var (
		mu   sync.Mutex
		msgs []string
	)

	logger := funcr.New(func(prefix, args string) {
		mu.Lock()
		defer mu.Unlock()

		msgs = append(msgs, args)
	}, funcr.Options{})

	return logr.NewContext(context.Background(), logger), func() []string {
		mu.Lock()
		defer mu.Unlock()

		return slices.Clone(msgs)
	}
}

func tupleConcurrentlyUpdated() error {
	return &pgconn.PgError{Code: sqlStateInternalError, Message: "tuple concurrently updated"}
}

// D-01: XX000 is retried, each retry is logged, and success follows.
func TestEnsure_RestrictRetriesConcurrentUpdate(t *testing.T) {
	fc := newFakeConn()
	fc.restrictErrs = []error{tupleConcurrentlyUpdated(), tupleConcurrentlyUpdated()}
	p := newTestProvisioner(t, fc.dialer())
	ctx, logs := captureLogs()

	require.NoError(t, p.Ensure(ctx, "hs_alpha", GeneratePassword(), testOwnerUID))

	txs := transactions(fc.stmts)
	require.Len(t, txs, 4, "role creation, two failed restrictions, one committed: %v", fc.stmts)
	require.Equal(t, "ROLLBACK", txs[1][len(txs[1])-1])
	require.Equal(t, "ROLLBACK", txs[2][len(txs[2])-1])
	require.Equal(t, "COMMIT", txs[3][len(txs[3])-1])

	retries := 0

	for _, msg := range logs() {
		if strings.Contains(msg, "retrying database CONNECT restriction") {
			retries++
		}
	}

	require.Equal(t, 2, retries, "one log entry per retry: %v", logs())
}

// D-01 "Persistent failure surfaced": when every attempt fails the error
// is returned; the restriction is never reported as done.
func TestEnsure_RestrictPersistentConcurrentUpdateFails(t *testing.T) {
	fc := newFakeConn()
	for range maxRestrictAttempts {
		fc.restrictErrs = append(fc.restrictErrs, tupleConcurrentlyUpdated())
	}

	p := newTestProvisioner(t, fc.dialer())

	err := p.Ensure(context.Background(), "hs_alpha", GeneratePassword(), testOwnerUID)
	require.Error(t, err)
	require.True(t, hasSQLState(err, sqlStateInternalError), "the XX000 cause is kept: %v", err)
	require.NotErrorIs(t, err, ErrCapacity)

	txs := transactions(fc.stmts)
	require.Len(t, txs, 1+maxRestrictAttempts, fc.stmts)

	for _, tx := range txs[1:] {
		require.Equal(t, "ROLLBACK", tx[len(tx)-1], "no failed restriction commits")
	}
}

// Any other restriction failure is not retried.
func TestEnsure_RestrictOtherErrorNotRetried(t *testing.T) {
	fc := newFakeConn()
	fc.restrictErrs = []error{&pgconn.PgError{Code: "42501", Message: "permission denied"}}
	p := newTestProvisioner(t, fc.dialer())

	require.Error(t, p.Ensure(context.Background(), "hs_alpha", GeneratePassword(), testOwnerUID))
	require.Len(t, transactions(fc.stmts), 2, fc.stmts)
}

// W-15 "Explicit cross-tenant grant removed": a role other than the owner
// and the admin holding CONNECT loses it; the owner and admin keep theirs.
func TestEnsure_RevokesExplicitCrossTenantGrants(t *testing.T) {
	fc := newFakeConn()
	fc.roleExists, fc.roleConnLimit, fc.roleComment = true, DefaultConnectionLimit, OwnerComment(testOwnerUID)
	fc.dbExists, fc.dbOwner, fc.dbComment = true, "hs_bravo", OwnerComment(testOwnerUID)
	fc.grantees = []string{"hs_alpha", "hs_bravo", "postgres", `odd"role`}
	p := newTestProvisioner(t, fc.dialer())

	require.NoError(t, p.Ensure(context.Background(), "hs_bravo", GeneratePassword(), testOwnerUID))
	require.True(t, fc.executed(`REVOKE CONNECT, TEMPORARY ON DATABASE "hs_bravo" FROM "hs_alpha"`), fc.execs)
	require.True(t, fc.executed(`REVOKE CONNECT, TEMPORARY ON DATABASE "hs_bravo" FROM "odd""role"`),
		"grantee names are quoted as identifiers: %v", fc.execs)
	require.False(t, fc.executed(`REVOKE CONNECT, TEMPORARY ON DATABASE "hs_bravo" FROM "hs_bravo"`), "owner keeps CONNECT")
	require.False(t, fc.executed(`REVOKE CONNECT, TEMPORARY ON DATABASE "hs_bravo" FROM "postgres"`), "admin keeps CONNECT")
	require.ElementsMatch(t, []string{"hs_bravo", "postgres"}, fc.grantees)

	// Converged: nothing more to revoke on the next reconcile.
	fc.execs = nil

	require.NoError(t, p.Ensure(context.Background(), "hs_bravo", GeneratePassword(), testOwnerUID))
	require.False(t, fc.executed(`REVOKE CONNECT, TEMPORARY ON DATABASE "hs_bravo" FROM "`), fc.execs)
}

// W-16: the rollback runs on a context detached from the cancelled
// reconcile context, with its own bound.
func TestEnsure_RollbackDetachedAndBounded(t *testing.T) {
	fc := newFakeConn()
	p := newTestProvisioner(t, fc.dialer())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// The reconcile is cancelled while the lock is awaited.
	fc.onLock = cancel
	fc.lockErr = context.Canceled

	start := time.Now()
	err := p.Ensure(ctx, "hs_alpha", GeneratePassword(), testOwnerUID)
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrCapacityLockBusy, "a cancellation is not lock contention")

	require.Len(t, fc.rollbacks, 1, fc.stmts)
	rb := fc.rollbacks[0]
	require.NoError(t, rb.err, "rollback must not inherit the cancellation")
	require.True(t, rb.hasDeadline, "rollback must have its own bound")
	require.LessOrEqual(t, rb.deadline.Sub(start), rollbackTimeout+time.Second)
}
