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
		"RESET ROLE", "WHOAMI?",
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

// Security review R-01: a database owned by the role stamped for this
// Tenant but carrying another Tenant's stamp can only have been stamped by
// the role itself (checkOwnership never lets one Tenant's role own another
// Tenant's database). It is dropped with the role, and the result flags
// the forged stamp.
func TestDrop_ForgedForeignStampOnOwnDatabaseDropped(t *testing.T) {
	fc := ownedFakeConn()
	fc.dbComment = OwnerComment(foreignOwnerUID)
	p := newTestProvisioner(t, fc.dialer())

	res, err := p.Drop(context.Background(), "hs_gamma", testOwnerUID)
	require.NoError(t, err)
	require.Equal(t, DropResult{
		DatabaseDropped:          true,
		RoleDropped:              true,
		DatabaseAttributedByRole: true,
		DatabaseStampForged:      true,
	}, res)
	require.False(t, fc.dbExists)
	require.False(t, fc.roleExists)
	require.True(t, fc.executed(sessionUnlockSQL), "lock released")
}

// A foreign stamp on a database that the role stamped for this Tenant does
// NOT own is still foreign: the database is kept and reported skipped, and
// the role, which owns nothing there, is dropped.
func TestDrop_ForeignStampedDatabaseOwnedByAnotherRoleKept(t *testing.T) {
	fc := ownedFakeConn()
	fc.dbComment, fc.dbOwner = OwnerComment(foreignOwnerUID), "hs_other"
	p := newTestProvisioner(t, fc.dialer())

	res, err := p.Drop(context.Background(), "hs_gamma", testOwnerUID)
	require.NoError(t, err)
	require.Equal(t, DropResult{DatabaseSkippedNotOwned: true, RoleDropped: true}, res)
	require.True(t, fc.dbExists, "the foreign database is kept")
	require.False(t, fc.executed("DROP DATABASE"))
	require.False(t, fc.roleExists)
}

// planDrop's attribution table, as a pure function.
func TestPlanDrop(t *testing.T) {
	ours := OwnerComment(testOwnerUID)
	theirs := OwnerComment(foreignOwnerUID)
	role := roleInfo{exists: true, comment: ours}

	tests := []struct {
		name     string
		role     roleInfo
		db       databaseInfo
		expected dropPlan
	}{
		{
			name:     "both ours",
			role:     role,
			db:       databaseInfo{exists: true, owner: "hs_gamma", comment: ours},
			expected: dropPlan{dropDatabase: true, dropRole: true},
		},
		{
			name: "forged foreign stamp, owned by our role",
			role: role,
			db:   databaseInfo{exists: true, owner: "hs_gamma", comment: theirs},
			expected: dropPlan{
				dropDatabase: true, dropRole: true,
				result: DropResult{DatabaseAttributedByRole: true, DatabaseStampForged: true},
			},
		},
		{
			name:     "nulled stamp, owned by our role",
			role:     role,
			db:       databaseInfo{exists: true, owner: "hs_gamma"},
			expected: dropPlan{dropDatabase: true, dropRole: true, result: DropResult{DatabaseAttributedByRole: true}},
		},
		{
			name:     "foreign stamp, owned by another role",
			role:     role,
			db:       databaseInfo{exists: true, owner: "hs_other", comment: theirs},
			expected: dropPlan{dropRole: true, result: DropResult{DatabaseSkippedNotOwned: true}},
		},
		{
			name:     "role not ours",
			role:     roleInfo{exists: true, comment: theirs},
			db:       databaseInfo{exists: true, owner: "hs_gamma", comment: theirs},
			expected: dropPlan{result: DropResult{DatabaseSkippedNotOwned: true, RoleSkippedNotOwned: true}},
		},
		{
			name:     "absent",
			expected: dropPlan{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.expected, planDrop(tt.role, tt.db, "hs_gamma", testOwnerUID))
		})
	}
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
	// roleReset records SET ROLE NONE on this connection.
	roleReset bool
}

func (m *markedConn) Close(context.Context) error {
	m.stmts = append(m.stmts, "CLOSE "+m.database)

	return nil
}

// Exec models a role default on the database (fakeConn.defaultRoleDBs):
// until SET ROLE NONE, DROP OWNED runs as the database owner and is
// denied.
func (m *markedConn) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	tag, err := m.fakeConn.Exec(ctx, sql, args...)

	switch {
	case sql == resetRoleSQL:
		m.roleReset = true
	case strings.HasPrefix(sql, "DROP OWNED") && m.runsAsOwner():
		return pgconn.CommandTag{}, &pgconn.PgError{Code: "42501", Message: "permission denied to drop objects"}
	}

	return tag, err
}

// QueryRow answers the session identity check for this connection.
func (m *markedConn) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if sql != sessionIdentitySQL {
		return m.fakeConn.QueryRow(ctx, sql, args...)
	}

	m.stmts = append(m.stmts, sql)
	matches := !m.runsAsOwner() && !slices.Contains(m.stuckIdentityDBs, m.database)

	return fakeRow{vals: []any{matches}}
}

// runsAsOwner reports whether the session still has the database's role
// default as its current_user.
func (m *markedConn) runsAsOwner() bool {
	return slices.Contains(m.defaultRoleDBs, m.database) && !m.roleReset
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
		"RESET ROLE", "WHOAMI?",
		"SET", "LOCK", "DB?", "ROLE?",
		"TERMINATE", "DROP DATABASE",
		"ALTER ROLE", "TERMINATE", "DEPS?",
		"CONNECT", "RESET ROLE", "WHOAMI?", "DROP OWNED", "CLOSE",
		"CONNECT", "RESET ROLE", "WHOAMI?", "DROP OWNED", "CLOSE",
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
			require.Equal(t, []string{"RESET ROLE", "WHOAMI?", "SET", "LOCK"}, dropKinds(fc.stmts), "nothing after the failed lock")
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

// Security review R-02: a dependent database whose owner made it refuse
// connections is still visited. The admin opens it (ALLOW_CONNECTIONS
// true), revokes the role's grants there over a separate connection, and
// closes it again before the role is dropped; the result records it.
func TestDrop_ClosedDependentDatabaseOpenedAndRestored(t *testing.T) {
	fc := ownedFakeConn()
	fc.dependentDBs = []string{"hs_bravo", "hs_delta"}
	fc.closedDBs = []string{"hs_bravo"}

	var dials []dbDial

	p := newTestProvisioner(t, nil)
	p.dial = recordingDialer(fc, p.admin.DBName, &dials)

	res, err := p.Drop(context.Background(), "hs_gamma", testOwnerUID)
	require.NoError(t, err)
	require.Equal(t, DropResult{
		DatabaseDropped:   true,
		RoleDropped:       true,
		ReopenedDatabases: []ReopenedDatabase{{Name: "hs_bravo", Restored: true}},
	}, res)

	require.Equal(t, []string{
		"RESET ROLE", "WHOAMI?",
		"SET", "LOCK", "DB?", "ROLE?",
		"TERMINATE", "DROP DATABASE",
		"ALTER ROLE", "TERMINATE", "DEPS?",
		"ALTER DATABASE", "CONNECT", "RESET ROLE", "WHOAMI?", "DROP OWNED", "CLOSE", "ALTER DATABASE",
		"CONNECT", "RESET ROLE", "WHOAMI?", "DROP OWNED", "CLOSE",
		"DROP OWNED", "DROP ROLE",
		"UNLOCK",
	}, dropKinds(fc.stmts))

	require.True(t, fc.executed(`ALTER DATABASE "hs_bravo" ALLOW_CONNECTIONS true`), fc.execs)
	require.True(t, fc.executed(`ALTER DATABASE "hs_bravo" ALLOW_CONNECTIONS false`), fc.execs)
	require.False(t, fc.executed(`ALTER DATABASE "hs_delta"`), "an open database is not touched")
}

// The restore runs even when DROP OWNED in the opened database fails, on a
// context that is not the (cancelled) reconcile context; the error names
// the database and the role is kept.
func TestDrop_ClosedDependentDatabaseRestoredOnFailure(t *testing.T) {
	fc := ownedFakeConn()
	fc.dependentDBs = []string{"hs_bravo"}
	fc.closedDBs = []string{"hs_bravo"}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var (
		dials      []dbDial
		restoreErr error
	)

	p := newTestProvisioner(t, nil)
	p.dial = func(dctx context.Context, cfg *pgx.ConnConfig) (conn, error) {
		if cfg.Database == "hs_bravo" {
			cancel() // the reconcile is cancelled while the database is open

			return nil, errors.New("connection refused")
		}

		return recordingDialer(fc, p.admin.DBName, &dials)(dctx, cfg)
	}

	restoring := &restoreObserver{fakeConn: fc, err: &restoreErr}
	inner := p.dial
	p.dial = func(dctx context.Context, cfg *pgx.ConnConfig) (conn, error) {
		c, err := inner(dctx, cfg)
		if err != nil || cfg.Database != p.admin.DBName {
			return c, err
		}

		return restoring, nil
	}

	res, err := p.Drop(ctx, "hs_gamma", testOwnerUID)
	require.Error(t, err)
	require.Contains(t, err.Error(), `"hs_bravo"`)
	require.Equal(t, []ReopenedDatabase{{Name: "hs_bravo", Restored: true}}, res.ReopenedDatabases)
	require.False(t, res.RoleDropped)
	require.True(t, fc.roleExists)
	require.True(t, fc.executed(`ALTER DATABASE "hs_bravo" ALLOW_CONNECTIONS false`), "restored despite the failure")
	require.NoError(t, restoreErr, "the restore ran on a live context")
}

// A restore that fails is reported, naming the database.
func TestDrop_ClosedDependentDatabaseRestoreFailureReported(t *testing.T) {
	fc := ownedFakeConn()
	fc.dependentDBs = []string{"hs_bravo"}
	fc.closedDBs = []string{"hs_bravo"}
	fc.execErrs = map[string]error{`ALTER DATABASE "hs_bravo" ALLOW_CONNECTIONS false`: errors.New("injected")}

	var dials []dbDial

	p := newTestProvisioner(t, nil)
	p.dial = recordingDialer(fc, p.admin.DBName, &dials)

	res, err := p.Drop(context.Background(), "hs_gamma", testOwnerUID)
	require.Error(t, err)
	require.Contains(t, err.Error(), `restore ALLOW_CONNECTIONS false on database "hs_bravo"`)
	require.False(t, res.RoleDropped, "the role is not dropped while a database may be left open")
	require.Equal(t, []ReopenedDatabase{{Name: "hs_bravo", Restored: false}}, res.ReopenedDatabases,
		"a failed restore is reported per database (security review RR-03)")
}

// Security review RR-03: with two closed dependent databases, each restore
// outcome is reported for its own database: the first was closed again,
// the second was left open.
func TestDrop_ReopenedDatabasesReportRestorePerDatabase(t *testing.T) {
	fc := ownedFakeConn()
	fc.dependentDBs = []string{"hs_bravo", "hs_delta"}
	fc.closedDBs = []string{"hs_bravo", "hs_delta"}
	fc.execErrs = map[string]error{`ALTER DATABASE "hs_delta" ALLOW_CONNECTIONS false`: errors.New("injected")}

	var dials []dbDial

	p := newTestProvisioner(t, nil)
	p.dial = recordingDialer(fc, p.admin.DBName, &dials)

	res, err := p.Drop(context.Background(), "hs_gamma", testOwnerUID)
	require.ErrorContains(t, err, `restore ALLOW_CONNECTIONS false on database "hs_delta"`)
	require.Equal(t, []ReopenedDatabase{
		{Name: "hs_bravo", Restored: true},
		{Name: "hs_delta", Restored: false},
	}, res.ReopenedDatabases)
	require.False(t, res.RoleDropped)
	require.True(t, fc.roleExists)
}

// Security review RR-01: a database owner can ALTER DATABASE ... SET role
// to its own role, which the admin (a member of every role) assumes at
// session start; DROP OWNED would then be denied. Each admin session runs
// SET ROLE NONE and checks current_user = session_user before DROP OWNED,
// so the purge still succeeds.
func TestDrop_DatabaseRoleDefaultResetBeforeDropOwned(t *testing.T) {
	fc := ownedFakeConn()
	fc.dependentDBs = []string{"hs_bravo"}
	fc.defaultRoleDBs = []string{"hs_bravo"}

	var dials []dbDial

	p := newTestProvisioner(t, nil)
	p.dial = recordingDialer(fc, p.admin.DBName, &dials)

	res, err := p.Drop(context.Background(), "hs_gamma", testOwnerUID)
	require.NoError(t, err)
	require.Equal(t, DropResult{DatabaseDropped: true, RoleDropped: true}, res)

	kinds := dropKinds(fc.stmts)
	connect := slices.Index(kinds, "CONNECT")
	require.GreaterOrEqual(t, connect, 0, kinds)
	require.Equal(t, []string{"CONNECT", "RESET ROLE", "WHOAMI?", "DROP OWNED", "CLOSE"}, kinds[connect:connect+5],
		"the role is reset and checked before DROP OWNED in the dependent database")
	require.Equal(t, []string{"RESET ROLE", "WHOAMI?"}, kinds[:2], "and first on the maintenance connection")
	require.True(t, fc.executed(resetRoleSQL))
}

// Security review RR-01: when current_user still differs from
// session_user after SET ROLE NONE, Drop fails with ErrAdminIdentityChanged
// naming the database; nothing is dropped there and the role is kept.
func TestDrop_SessionIdentityAssertionFails(t *testing.T) {
	t.Run("dependent database", func(t *testing.T) {
		fc := ownedFakeConn()
		fc.dependentDBs = []string{"hs_bravo"}
		fc.stuckIdentityDBs = []string{"hs_bravo"}

		var dials []dbDial

		p := newTestProvisioner(t, nil)
		p.dial = recordingDialer(fc, p.admin.DBName, &dials)

		res, err := p.Drop(context.Background(), "hs_gamma", testOwnerUID)
		require.ErrorIs(t, err, ErrAdminIdentityChanged)
		require.Contains(t, err.Error(), `"hs_bravo"`)
		require.Equal(t, DropResult{DatabaseDropped: true}, res)
		require.True(t, fc.roleExists)
		require.Zero(t, countKind(fc.execs, `DROP OWNED BY "hs_gamma"`), "no DROP OWNED runs: %v", fc.stmts)
		require.Equal(t, "UNLOCK", stmtKind(fc.stmts[len(fc.stmts)-1]))
	})

	t.Run("maintenance database", func(t *testing.T) {
		fc := ownedFakeConn()
		fc.adminIdentityStuck = true
		p := newTestProvisioner(t, fc.dialer())

		res, err := p.Drop(context.Background(), "hs_gamma", testOwnerUID)
		require.ErrorIs(t, err, ErrAdminIdentityChanged)
		require.Contains(t, err.Error(), `"`+p.admin.DBName+`"`)
		require.Equal(t, DropResult{}, res)
		require.Equal(t, []string{"RESET ROLE", "WHOAMI?"}, dropKinds(fc.stmts), "nothing runs, not even the lock")
		require.True(t, fc.dbExists)
		require.True(t, fc.roleExists)
	})
}

// template0 is never opened for connections.
func TestDrop_DependencyInTemplate0Refused(t *testing.T) {
	fc := ownedFakeConn()
	fc.dependentDBs = []string{"template0"}
	fc.closedDBs = []string{"template0"}
	p := newTestProvisioner(t, fc.dialer())

	_, err := p.Drop(context.Background(), "hs_gamma", testOwnerUID)
	require.ErrorContains(t, err, `"template0"`)
	require.False(t, fc.executed("ALTER DATABASE"))
	require.True(t, fc.roleExists)
}

// restoreObserver records the context state of the ALLOW_CONNECTIONS false
// restore on the admin connection.
type restoreObserver struct {
	*fakeConn

	err *error
}

func (r *restoreObserver) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if strings.HasSuffix(sql, "ALLOW_CONNECTIONS false") {
		*r.err = ctx.Err()
	}

	return r.fakeConn.Exec(ctx, sql, args...)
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
