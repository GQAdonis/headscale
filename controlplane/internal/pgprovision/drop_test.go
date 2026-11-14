package pgprovision

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

// foreignOwnerUID is a well-formed UID of another Tenant object.
const foreignOwnerUID = "9a1b2c3d-4e5f-4a6b-8c7d-0e1f2a3b4c5d"

// ownedFakeConn is a server holding hs_gamma's database and role, both
// stamped with testOwnerUID, with sessions on the database and as the role.
func ownedFakeConn() *fakeConn {
	fc := newFakeConn()
	fc.dbExists, fc.dbOwner, fc.dbComment = true, "hs_gamma", OwnerComment(testOwnerUID)
	fc.roleExists, fc.roleComment = true, OwnerComment(testOwnerUID)
	fc.tenantRoles = 1
	fc.dbSessions, fc.roleSessions = 2, 1

	return fc
}

// dropKinds returns the kinds of the statements Drop ran, in order.
func dropKinds(stmts []string) []string {
	kinds := make([]string, 0, len(stmts))

	for _, sql := range stmts {
		k := stmtKind(sql)
		if k == "DROP" {
			k = strings.Join(strings.Fields(sql)[:2], " ")
		}

		kinds = append(kinds, k)
	}

	return kinds
}

// executedDrop reports whether any DROP or session termination ran.
func executedDrop(fc *fakeConn) bool {
	return slices.ContainsFunc(dropKinds(fc.stmts), func(k string) bool {
		return strings.HasPrefix(k, "DROP") || k == "TERMINATE"
	})
}

func TestDrop_RefusesInvalidInputWithoutSQL(t *testing.T) {
	p := newTestProvisioner(t, refusingDialer(t))

	for _, name := range []string{`hs_a"; DROP DATABASE postgres; --`, "postgres", ""} {
		_, err := p.Drop(context.Background(), name, testOwnerUID)
		require.ErrorIs(t, err, ErrInvalidIdentifier, name)
	}

	_, err := p.Drop(context.Background(), "hs_gamma", "not-a-uid")
	require.ErrorIs(t, err, ErrInvalidOwner)
}

// Spec "Owned objects dropped": under one session-level lock, taken before
// the ownership lookup and released at the end, the database's sessions
// are terminated and it is dropped, then the role loses LOGIN, its
// sessions are terminated, the databases depending on it are listed (none
// here), and it is dropped. Identifiers are quoted.
func TestDrop_OwnedObjectsDroppedInOrder(t *testing.T) {
	fc := ownedFakeConn()
	p := newTestProvisioner(t, fc.dialer())

	res, err := p.Drop(context.Background(), "hs_gamma", testOwnerUID)
	require.NoError(t, err)
	require.Equal(t, DropResult{DatabaseDropped: true, RoleDropped: true}, res)

	require.Equal(t, []string{
		"SET", "LOCK", "DB?", "ROLE?",
		"TERMINATE", "DROP DATABASE",
		"ALTER ROLE", "TERMINATE", "DEPS?", "DROP OWNED", "DROP ROLE",
		"UNLOCK",
	}, dropKinds(fc.stmts))

	require.True(t, fc.executed(`ALTER ROLE "hs_gamma" NOLOGIN`), fc.execs)

	require.True(t, fc.executed(`DROP DATABASE IF EXISTS "hs_gamma" WITH (FORCE)`), fc.execs)
	require.True(t, fc.executed(`DROP OWNED BY "hs_gamma"`), fc.execs)
	require.True(t, fc.executed(`DROP ROLE IF EXISTS "hs_gamma"`), fc.execs)
	require.Zero(t, fc.dbSessions, "database sessions terminated")
	require.Zero(t, fc.roleSessions, "role sessions terminated")
	require.False(t, fc.dbExists)
	require.False(t, fc.roleExists)
	require.False(t, slices.Contains(fc.execs, "BEGIN"), "DROP DATABASE cannot run in a transaction")
}

// Spec "Foreign or unstamped objects skipped": a database or role carrying
// another UID or no stamp survives, and the result reports it skipped, not
// an error.
func TestDrop_NotOwnedSkipped(t *testing.T) {
	for name, stamp := range map[string]string{
		"foreign stamp": OwnerComment(foreignOwnerUID),
		"missing stamp": "",
	} {
		t.Run(name, func(t *testing.T) {
			fc := ownedFakeConn()
			fc.dbComment, fc.roleComment = stamp, stamp
			p := newTestProvisioner(t, fc.dialer())

			res, err := p.Drop(context.Background(), "hs_gamma", testOwnerUID)
			require.NoError(t, err)
			require.Equal(t, DropResult{DatabaseSkippedNotOwned: true, RoleSkippedNotOwned: true}, res)
			require.False(t, executedDrop(fc), "nothing may be terminated or dropped: %v", fc.stmts)
			require.True(t, fc.dbExists)
			require.True(t, fc.roleExists)
			require.Equal(t, 2, fc.dbSessions)
			require.True(t, fc.executed(sessionUnlockSQL), "lock released")
		})
	}
}

// An owned database next to a foreign role: the database is dropped, the
// role kept and reported skipped.
func TestDrop_MixedOwnership(t *testing.T) {
	fc := ownedFakeConn()
	fc.roleComment = OwnerComment(foreignOwnerUID)
	p := newTestProvisioner(t, fc.dialer())

	res, err := p.Drop(context.Background(), "hs_gamma", testOwnerUID)
	require.NoError(t, err)
	require.Equal(t, DropResult{DatabaseDropped: true, RoleSkippedNotOwned: true}, res)
	require.False(t, fc.dbExists)
	require.True(t, fc.roleExists)
	require.False(t, fc.executed("DROP ROLE"))
	require.Equal(t, 1, fc.roleSessions, "a foreign role's sessions are not terminated")
}

// Threat model L3: the tenant role owns its database and can rewrite the
// database comment. A database whose stamp is missing, nulled or replaced
// by text that is not a stamp is still dropped when its owner is the role
// stamped for this Tenant (the role stamp cannot be forged), and the
// result flags the attribution.
func TestDrop_UnstampedDatabaseOwnedByStampedRoleDropped(t *testing.T) {
	for name, comment := range map[string]string{
		"missing or nulled stamp": "",
		"not a stamp":             "harmless looking text",
	} {
		t.Run(name, func(t *testing.T) {
			fc := ownedFakeConn()
			fc.dbComment = comment
			p := newTestProvisioner(t, fc.dialer())

			res, err := p.Drop(context.Background(), "hs_gamma", testOwnerUID)
			require.NoError(t, err)
			require.Equal(t, DropResult{DatabaseDropped: true, RoleDropped: true, DatabaseAttributedByRole: true}, res)
			require.False(t, fc.dbExists)
			require.False(t, fc.roleExists)
		})
	}
}

// An unstamped database is never attributed through a role that is not
// stamped for this Tenant, nor through an owner that is not the role.
func TestDrop_UnstampedDatabaseNotAttributedWithoutStampedOwnerRole(t *testing.T) {
	t.Run("role not stamped", func(t *testing.T) {
		fc := ownedFakeConn()
		fc.dbComment, fc.roleComment = "", OwnerComment(foreignOwnerUID)
		p := newTestProvisioner(t, fc.dialer())

		res, err := p.Drop(context.Background(), "hs_gamma", testOwnerUID)
		require.NoError(t, err)
		require.Equal(t, DropResult{DatabaseSkippedNotOwned: true, RoleSkippedNotOwned: true}, res)
		require.False(t, executedDrop(fc), fc.stmts)
	})

	t.Run("owned by another role", func(t *testing.T) {
		fc := ownedFakeConn()
		fc.dbComment, fc.dbOwner = "", "someone_else"
		p := newTestProvisioner(t, fc.dialer())

		res, err := p.Drop(context.Background(), "hs_gamma", testOwnerUID)
		require.NoError(t, err)
		require.Equal(t, DropResult{DatabaseSkippedNotOwned: true, RoleDropped: true}, res)
		require.True(t, fc.dbExists, "the database is kept")
		require.False(t, fc.executed("DROP DATABASE"))
	})
}

// A database stamped for another Tenant is foreign even when the role
// stamped for this one owns it: the role cannot be dropped while it owns
// a kept database, so Drop refuses before dropping anything.
func TestDrop_RoleOwningForeignStampedDatabaseRefused(t *testing.T) {
	fc := ownedFakeConn()
	fc.dbComment = OwnerComment(foreignOwnerUID)
	p := newTestProvisioner(t, fc.dialer())

	res, err := p.Drop(context.Background(), "hs_gamma", testOwnerUID)
	require.ErrorIs(t, err, ErrRoleOwnsRetainedDatabase)
	require.Equal(t, DropResult{DatabaseSkippedNotOwned: true}, res)
	require.False(t, executedDrop(fc), fc.stmts)
	require.True(t, fc.executed(sessionUnlockSQL), "lock released")
}

// dbDial is one connection opened by the provisioner.
type dbDial struct {
	database string
	user     string
}

// recordingDialer returns fc for every dial, records each dial's target,
// and marks the dial and the close of every connection to a database other
// than the admin's in fc.stmts, so statement order can be asserted across
// connections.
func recordingDialer(fc *fakeConn, adminDB string, dials *[]dbDial) dialFunc {
	return func(_ context.Context, cfg *pgx.ConnConfig) (conn, error) {
		*dials = append(*dials, dbDial{database: cfg.Database, user: cfg.User})

		if cfg.Database == adminDB {
			return fc, nil
		}

		fc.stmts = append(fc.stmts, "CONNECT "+cfg.Database)

		return &markedConn{fakeConn: fc, database: cfg.Database}, nil
	}
}

// markedConn is fc seen through a connection to database.
type markedConn struct {
	*fakeConn

	database string
}

func (m *markedConn) Close(context.Context) error {
	m.stmts = append(m.stmts, "CLOSE "+m.database)

	return nil
}

// Threat model L4: before DROP ROLE, every other database in which the
// role still owns objects or holds grants (another tenant granting to it
// inside its own database) is visited over a separate admin connection,
// with the admin's settings and only the database changed, and DROP OWNED
// runs there; then the maintenance database's DROP OWNED and DROP ROLE.
func TestDrop_RevokesRoleDependenciesInEveryDatabase(t *testing.T) {
	fc := ownedFakeConn()
	fc.dependentDBs = []string{"hs_bravo", "hs_delta"}

	var dials []dbDial

	p := newTestProvisioner(t, nil)
	p.dial = recordingDialer(fc, p.admin.DBName, &dials)

	res, err := p.Drop(context.Background(), "hs_gamma", testOwnerUID)
	require.NoError(t, err)
	require.Equal(t, DropResult{DatabaseDropped: true, RoleDropped: true}, res)

	require.Equal(t, []string{
		"SET", "LOCK", "DB?", "ROLE?",
		"TERMINATE", "DROP DATABASE",
		"ALTER ROLE", "TERMINATE", "DEPS?",
		"CONNECT", "DROP OWNED", "CLOSE",
		"CONNECT", "DROP OWNED", "CLOSE",
		"DROP OWNED", "DROP ROLE",
		"UNLOCK",
	}, dropKinds(fc.stmts))

	require.Equal(t, []dbDial{
		{database: p.admin.DBName, user: p.admin.User},
		{database: "hs_bravo", user: p.admin.User},
		{database: "hs_delta", user: p.admin.User},
	}, dials, "each dependent database is reached as the admin")
	require.Equal(t, 3, countKind(fc.execs, `DROP OWNED BY "hs_gamma"`))
}

// A DROP OWNED failing in a dependent database is an error naming that
// database; the role is not dropped and the lock is released.
func TestDrop_DependentDatabaseFailureKeepsRole(t *testing.T) {
	fc := ownedFakeConn()
	fc.dependentDBs = []string{"hs_bravo"}

	var dials []dbDial

	p := newTestProvisioner(t, nil)
	p.dial = func(ctx context.Context, cfg *pgx.ConnConfig) (conn, error) {
		if cfg.Database == "hs_bravo" {
			return nil, errors.New("connection refused")
		}

		return recordingDialer(fc, p.admin.DBName, &dials)(ctx, cfg)
	}

	res, err := p.Drop(context.Background(), "hs_gamma", testOwnerUID)
	require.Error(t, err)
	require.Contains(t, err.Error(), `"hs_bravo"`)
	require.Equal(t, DropResult{DatabaseDropped: true}, res)
	require.True(t, fc.roleExists)
	require.False(t, fc.executed("DROP ROLE"))
	require.Equal(t, "UNLOCK", stmtKind(fc.stmts[len(fc.stmts)-1]))
}

// Spec "Already absent": with neither object present Drop succeeds without
// executing a drop, and a second Drop after a successful one does the same.
func TestDrop_AbsentIsNoop(t *testing.T) {
	fc := newFakeConn()
	p := newTestProvisioner(t, fc.dialer())

	res, err := p.Drop(context.Background(), "hs_gamma", testOwnerUID)
	require.NoError(t, err)
	require.Equal(t, DropResult{}, res)
	require.False(t, executedDrop(fc), fc.stmts)

	owned := ownedFakeConn()
	p = newTestProvisioner(t, owned.dialer())

	_, err = p.Drop(context.Background(), "hs_gamma", testOwnerUID)
	require.NoError(t, err)

	owned.stmts = nil

	res, err = p.Drop(context.Background(), "hs_gamma", testOwnerUID)
	require.NoError(t, err)
	require.Equal(t, DropResult{}, res, "second drop")
	require.False(t, executedDrop(owned), owned.stmts)
}

// Spec "Lock timeout surfaced": a lock wait that hits its bound is an
// error (ErrCapacityLockBusy); nothing is looked up or dropped, and the
// lock wait was bounded by the context deadline.
func TestDrop_LockTimeoutIsError(t *testing.T) {
	for name, lockErr := range map[string]error{
		"server lock_timeout":     &pgconn.PgError{Code: sqlStateLockNotAvailable, Message: "canceling statement due to lock timeout"},
		"client context deadline": context.DeadlineExceeded,
	} {
		t.Run(name, func(t *testing.T) {
			fc := ownedFakeConn()
			fc.lockErr = lockErr
			p := newTestProvisioner(t, fc.dialer())

			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()

			res, err := p.Drop(ctx, "hs_gamma", testOwnerUID)
			require.ErrorIs(t, err, ErrCapacityLockBusy)
			require.Equal(t, DropResult{}, res)
			require.Equal(t, []string{"SET", "LOCK"}, dropKinds(fc.stmts), "nothing after the failed lock")
			require.True(t, fc.dbExists)
			require.True(t, fc.roleExists)

			values := setSessionLockTimeoutValues(t, fc.stmts)
			require.Len(t, values, 1)
			require.LessOrEqual(t, values[0], int((2*time.Second - lockWaitMargin).Milliseconds()))
		})
	}
}

// The lock is taken exactly once (never nested) and released even when a
// drop fails; a failing database drop is an error and the role is kept.
func TestDrop_DatabaseDropErrorKeepsRoleAndReleasesLock(t *testing.T) {
	fc := ownedFakeConn()
	fc.execErrs = map[string]error{"DROP DATABASE": errors.New("database is being accessed by other users")}
	p := newTestProvisioner(t, fc.dialer())

	res, err := p.Drop(context.Background(), "hs_gamma", testOwnerUID)
	require.Error(t, err)
	require.Contains(t, err.Error(), "drop database hs_gamma")
	require.Equal(t, DropResult{}, res)
	require.True(t, fc.roleExists, "the role is never dropped before its database")
	require.False(t, fc.executed("DROP ROLE"))

	kinds := dropKinds(fc.stmts)
	require.Equal(t, 1, countKind(kinds, "LOCK"), "lock taken once: %v", kinds)
	require.Equal(t, "UNLOCK", kinds[len(kinds)-1])
}

// A failing role drop is an error; the database drop that preceded it is
// reported.
func TestDrop_RoleDropErrorReported(t *testing.T) {
	fc := ownedFakeConn()
	fc.execErrs = map[string]error{"DROP ROLE": &pgconn.PgError{Code: "2BP01", Message: "role cannot be dropped"}}
	p := newTestProvisioner(t, fc.dialer())

	res, err := p.Drop(context.Background(), "hs_gamma", testOwnerUID)
	require.Error(t, err)
	require.True(t, hasSQLState(err, "2BP01"))
	require.Equal(t, DropResult{DatabaseDropped: true}, res)
}

// The admin password never appears in a Drop error.
func TestDrop_DialErrorOmitsCredentials(t *testing.T) {
	p := newTestProvisioner(t, func(context.Context, *pgx.ConnConfig) (conn, error) {
		return nil, errors.New("dial failed for password s3cret-admin-password")
	})

	_, err := p.Drop(context.Background(), "hs_gamma", testOwnerUID)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "s3cret-admin-password")
}

func countKind(kinds []string, kind string) int {
	n := 0

	for _, k := range kinds {
		if k == kind {
			n++
		}
	}

	return n
}

// setSessionLockTimeoutValues returns the millisecond values of every
// session-level SET lock_timeout statement.
func setSessionLockTimeoutValues(t *testing.T, stmts []string) []int {
	t.Helper()

	var out []int

	for _, sql := range stmts {
		if strings.HasPrefix(sql, "SET lock_timeout = ") {
			out = append(out, setLockTimeoutValues(t, []string{strings.Replace(sql, "SET ", "SET LOCAL ", 1)})...)
		}
	}

	return out
}
