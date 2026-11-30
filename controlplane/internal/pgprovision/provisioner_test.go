package pgprovision

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

// testOwnerUID is a well-formed Tenant UID.
const testOwnerUID = "0b6f6c2e-6a2b-4c3e-9f1a-2d4e5f60718a"

// refusingDialer fails the test if the provisioner tries to connect.
func refusingDialer(t *testing.T) dialFunc {
	t.Helper()

	return func(context.Context, *pgx.ConnConfig) (conn, error) {
		t.Error("provisioner connected to postgres for input it must refuse")

		return nil, errors.New("unexpected dial")
	}
}

func newTestProvisioner(t *testing.T, dial dialFunc) *Provisioner {
	t.Helper()

	admin, err := ParseAdminSecret(validAdminData())
	require.NoError(t, err)

	return &Provisioner{admin: admin, dial: dial, connectionLimit: DefaultConnectionLimit}
}

// Spec "Injection-safe identifiers / Unexpected identifier refused": an
// identifier with a quote or semicolon returns an error before any SQL.
func TestEnsureRefusesUnsafeIdentifierWithoutSQL(t *testing.T) {
	p := newTestProvisioner(t, refusingDialer(t))

	for _, name := range []string{`hs_a"; DROP DATABASE postgres; --`, "hs_a;b", "hs_a'b", "postgres", ""} {
		err := p.Ensure(context.Background(), name, GeneratePassword(), testOwnerUID)
		require.ErrorIs(t, err, ErrInvalidIdentifier, name)
	}
}

func TestEnsureRefusesWeakPasswordWithoutSQL(t *testing.T) {
	p := newTestProvisioner(t, refusingDialer(t))

	err := p.Ensure(context.Background(), "hs_alpha", "short", testOwnerUID)
	require.ErrorIs(t, err, ErrInvalidPassword)
}

func TestEnsureDialErrorOmitsCredentials(t *testing.T) {
	password := GeneratePassword()

	p := newTestProvisioner(t, func(_ context.Context, cfg *pgx.ConnConfig) (conn, error) {
		// A driver error that (hypothetically) echoed the password.
		return nil, errors.New("dial failed for password " + cfg.Password)
	})

	err := p.Ensure(context.Background(), "hs_alpha", password, testOwnerUID)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "s3cret-admin-password")
	require.NotContains(t, err.Error(), password)
	require.Contains(t, err.Error(), "connect to postgres")
}

func TestEnsureRefusesInvalidOwnerAndLimitWithoutSQL(t *testing.T) {
	p := newTestProvisioner(t, refusingDialer(t))

	err := p.Ensure(context.Background(), "hs_alpha", GeneratePassword(), "not-a-uid")
	require.ErrorIs(t, err, ErrInvalidOwner)

	p.connectionLimit = 1
	err = p.Ensure(context.Background(), "hs_alpha", GeneratePassword(), testOwnerUID)
	require.ErrorIs(t, err, ErrInvalidConnectionLimit)
}

// fakeConn is a scripted Postgres server: it answers the provisioner's
// catalog queries from its fields and records every statement.
type fakeConn struct {
	dbExists  bool
	dbOwner   string
	dbComment string

	roleExists     bool
	roleExtra      bool
	roleComment    string
	roleConnLimit  int
	maxConnections int
	reserved       int
	tenantRoles    int

	// lockErr is returned by the capacity advisory lock statement.
	lockErr error
	// onLock runs before each advisory lock statement is answered.
	onLock func()
	// restrictErrs are returned, one per call, by the tenant database's
	// REVOKE ... FROM PUBLIC; a nil entry (or an exhausted list) succeeds.
	restrictErrs []error
	// grantees are the roles holding an explicit CONNECT or TEMPORARY
	// grant on the tenant database.
	grantees []string
	// rollbacks record the context state each ROLLBACK ran with.
	rollbacks []rollbackCall
	// onRoleLookup runs before each role lookup is answered.
	onRoleLookup func()
	// dbSessions and roleSessions are the sessions connected to the tenant
	// database and as the tenant role; termination zeroes them.
	dbSessions   int
	roleSessions int
	// execErrs fails any Exec whose statement starts with the key.
	execErrs map[string]error
	// dependentDBs are the other databases where the tenant role still
	// owns objects or holds privileges (pg_shdepend).
	dependentDBs []string
	// closedDBs are the dependentDBs that refuse connections
	// (datallowconn false).
	closedDBs []string
	// adminIdentityStuck makes the maintenance database's session report
	// current_user <> session_user even after SET ROLE NONE.
	adminIdentityStuck bool
	// defaultRoleDBs are dependentDBs whose owner ran ALTER DATABASE ...
	// SET role: a session there runs as that role, and DROP OWNED is
	// denied, until SET ROLE NONE (security review RR-01). Modelled by
	// markedConn.
	defaultRoleDBs []string
	// stuckIdentityDBs are dependentDBs whose sessions report current_user
	// <> session_user even after SET ROLE NONE. Modelled by markedConn.
	stuckIdentityDBs []string

	execs []string
	args  [][]any
	// stmts records every statement and query, in order.
	stmts []string
}

// rollbackCall is the state of the context a ROLLBACK ran with, captured
// at the call (the context is cancelled once the rollback returns).
type rollbackCall struct {
	err         error
	deadline    time.Time
	hasDeadline bool
}

func newFakeConn() *fakeConn {
	return &fakeConn{maxConnections: 100, reserved: 3}
}

func (f *fakeConn) dialer() dialFunc {
	return func(context.Context, *pgx.ConnConfig) (conn, error) { return f, nil }
}

func (f *fakeConn) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	f.execs = append(f.execs, sql)
	f.args = append(f.args, args)
	f.stmts = append(f.stmts, sql)

	tenantPublicRevoke := strings.HasPrefix(sql, `REVOKE CONNECT, TEMPORARY ON DATABASE "`) && strings.HasSuffix(sql, " FROM PUBLIC")

	for prefix, err := range f.execErrs {
		if strings.HasPrefix(sql, prefix) {
			return pgconn.CommandTag{}, err
		}
	}

	switch {
	case sql == "ROLLBACK":
		deadline, ok := ctx.Deadline()
		f.rollbacks = append(f.rollbacks, rollbackCall{err: ctx.Err(), deadline: deadline, hasDeadline: ok})
	case sql == capacityLockSQL, sql == sessionLockSQL:
		if f.onLock != nil {
			f.onLock()
		}

		if f.lockErr != nil {
			return pgconn.CommandTag{}, f.lockErr
		}
	case tenantPublicRevoke && len(f.restrictErrs) > 0:
		err := f.restrictErrs[0]
		f.restrictErrs = f.restrictErrs[1:]

		if err != nil {
			return pgconn.CommandTag{}, err
		}
	case strings.HasPrefix(sql, `REVOKE CONNECT, TEMPORARY ON DATABASE "`):
		quoted := sql[strings.LastIndex(sql, " FROM ")+len(" FROM "):]
		grantee := strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(quoted, `"`), `"`), `""`, `"`)
		f.grantees = slices.DeleteFunc(f.grantees, func(g string) bool { return g == grantee })
	case strings.HasPrefix(sql, "DROP DATABASE"):
		f.dbExists, f.dbSessions = false, 0
	case strings.HasPrefix(sql, "DROP ROLE"):
		f.roleExists = false
		f.tenantRoles--
	case strings.HasPrefix(sql, "CREATE ROLE"):
		f.roleExists = true
		f.tenantRoles++
	case strings.HasPrefix(sql, "CREATE DATABASE"):
		f.dbExists = true
		f.dbOwner = strings.Trim(strings.Fields(sql)[2], `"`)
	case strings.HasPrefix(sql, "COMMENT ON DATABASE"):
		f.dbComment, _ = args[1].(string)
	case strings.HasPrefix(sql, "COMMENT ON ROLE"):
		f.roleComment, _ = args[1].(string)
	}

	return pgconn.CommandTag{}, nil
}

func (f *fakeConn) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	f.stmts = append(f.stmts, sql)

	switch {
	case sql == sessionIdentitySQL:
		return fakeRow{vals: []any{!f.adminIdentityStuck}}
	case sql == terminateDatabaseSessionsSQL:
		n := f.dbSessions
		f.dbSessions = 0

		return fakeRow{vals: []any{n}}
	case sql == terminateRoleSessionsSQL:
		n := f.roleSessions
		f.roleSessions = 0

		return fakeRow{vals: []any{n}}
	case strings.Contains(sql, "pg_shdepend"):
		allows := make([]bool, 0, len(f.dependentDBs))
		for _, db := range f.dependentDBs {
			allows = append(allows, !slices.Contains(f.closedDBs, db))
		}

		return fakeRow{vals: []any{slices.Clone(f.dependentDBs), allows}}
	case strings.Contains(sql, "aclexplode"):
		return fakeRow{vals: []any{slices.Clone(f.grantees)}}
	case strings.Contains(sql, "current_setting"):
		return fakeRow{vals: []any{f.maxConnections, f.reserved, f.tenantRoles}}
	case strings.Contains(sql, "pg_database"):
		if !f.dbExists {
			return fakeRow{err: pgx.ErrNoRows}
		}

		return fakeRow{vals: []any{f.dbOwner, f.dbComment}}
	case strings.Contains(sql, "pg_roles WHERE rolname = $1"):
		if f.onRoleLookup != nil {
			f.onRoleLookup()
		}

		if !f.roleExists {
			return fakeRow{err: pgx.ErrNoRows}
		}

		return fakeRow{vals: []any{f.roleExtra, f.roleConnLimit, f.roleComment}}
	}

	return fakeRow{err: fmt.Errorf("fake conn: unexpected query %q", sql)}
}

func (f *fakeConn) Close(context.Context) error { return nil }

// executed reports whether a statement starting with prefix ran.
func (f *fakeConn) executed(prefix string) bool {
	for _, sql := range f.execs {
		if strings.HasPrefix(sql, prefix) {
			return true
		}
	}

	return false
}

// touchedRole reports whether any statement changed a role.
func (f *fakeConn) touchedRole() bool {
	return f.executed("CREATE ROLE") || f.executed("ALTER ROLE") || f.executed("COMMENT ON ROLE")
}

type fakeRow struct {
	vals []any
	err  error
}

func (r fakeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}

	if len(dest) != len(r.vals) {
		return fmt.Errorf("fake row: scan of %d values into %d targets", len(r.vals), len(dest))
	}

	for i, d := range dest {
		switch d := d.(type) {
		case *string:
			*d, _ = r.vals[i].(string)
		case *bool:
			*d, _ = r.vals[i].(bool)
		case *int:
			*d, _ = r.vals[i].(int)
		case *[]string:
			*d, _ = r.vals[i].([]string)
		case *[]bool:
			*d, _ = r.vals[i].([]bool)
		default:
			return fmt.Errorf("fake row: unsupported target %T", d)
		}
	}

	return nil
}

// Review 6.4 H3: a new role carries the configured CONNECTION LIMIT.
func TestEnsure_CreateRoleSetsConnectionLimit(t *testing.T) {
	fc := newFakeConn()
	p := newTestProvisioner(t, fc.dialer())
	p.connectionLimit = 8

	require.NoError(t, p.Ensure(context.Background(), "hs_alpha", GeneratePassword(), testOwnerUID))
	require.True(t, fc.executed(`CREATE ROLE "hs_alpha" WITH `+roleAttributes+" CONNECTION LIMIT 8 PASSWORD $1"), fc.execs)
}

// Review 6.4 H3: a limit changed by hand is reset; a correct one is left.
func TestEnsure_ResetsDriftedConnectionLimit(t *testing.T) {
	fc := newFakeConn()
	fc.roleExists, fc.roleConnLimit, fc.roleComment = true, -1, OwnerComment(testOwnerUID) // unlimited
	p := newTestProvisioner(t, fc.dialer())
	p.connectionLimit = 8

	require.NoError(t, p.Ensure(context.Background(), "hs_alpha", GeneratePassword(), testOwnerUID))
	require.True(t, fc.executed(`ALTER ROLE "hs_alpha" WITH CONNECTION LIMIT 8`), fc.execs)

	fc.execs = nil
	fc.roleConnLimit = 8

	require.NoError(t, p.Ensure(context.Background(), "hs_alpha", GeneratePassword(), testOwnerUID))
	require.False(t, fc.executed(`ALTER ROLE "hs_alpha" WITH CONNECTION LIMIT`), "a converged limit is not rewritten")
}

// Review 6.4 H3: a new role is refused when tenant limits would exceed the
// server's connection budget; existing roles are still reconciled.
func TestEnsure_RefusesNewRoleBeyondCapacity(t *testing.T) {
	fc := newFakeConn()
	fc.maxConnections, fc.reserved, fc.tenantRoles = 100, 3, 11 // (11+1)*8 = 96 > 100-3-5
	p := newTestProvisioner(t, fc.dialer())
	p.connectionLimit = 8

	err := p.Ensure(context.Background(), "hs_alpha", GeneratePassword(), testOwnerUID)
	require.ErrorIs(t, err, ErrCapacity)
	require.False(t, fc.touchedRole())
	require.False(t, fc.executed("CREATE DATABASE"))

	fc.roleExists, fc.roleConnLimit, fc.roleComment = true, 8, OwnerComment(testOwnerUID)
	require.NoError(t, p.Ensure(context.Background(), "hs_alpha", GeneratePassword(), testOwnerUID),
		"the capacity check applies to new roles only")
}

// Review 6.4 M2: databases are copied from template0, never template1.
func TestEnsure_CreatesFromTemplate0(t *testing.T) {
	fc := newFakeConn()
	p := newTestProvisioner(t, fc.dialer())

	require.NoError(t, p.Ensure(context.Background(), "hs_alpha", GeneratePassword(), testOwnerUID))
	require.True(t, fc.executed(`CREATE DATABASE "hs_alpha" OWNER "hs_alpha" TEMPLATE template0`), fc.execs)
}

// Review 6.4 M2: PUBLIC loses CONNECT on the maintenance databases when the
// admin uses the default maintenance database, and only then.
func TestEnsure_RevokesMaintenanceConnect(t *testing.T) {
	fc := newFakeConn()
	p := newTestProvisioner(t, fc.dialer())
	p.admin.DBName = DefaultDBName

	require.NoError(t, p.Ensure(context.Background(), "hs_alpha", GeneratePassword(), testOwnerUID))
	require.True(t, fc.executed("REVOKE CONNECT, TEMPORARY ON DATABASE postgres FROM PUBLIC"), fc.execs)
	require.True(t, fc.executed("REVOKE CONNECT ON DATABASE template1 FROM PUBLIC"), fc.execs)

	other := newFakeConn()
	p = newTestProvisioner(t, other.dialer())
	p.admin.DBName = "maintenance"

	require.NoError(t, p.Ensure(context.Background(), "hs_alpha", GeneratePassword(), testOwnerUID))
	require.False(t, other.executed("REVOKE CONNECT, TEMPORARY ON DATABASE postgres"), other.execs)
}

// Review 6.4 M4: a new database is stamped with the Tenant UID.
func TestEnsure_StampsUIDOnCreate(t *testing.T) {
	fc := newFakeConn()
	p := newTestProvisioner(t, fc.dialer())

	require.NoError(t, p.Ensure(context.Background(), "hs_alpha", GeneratePassword(), testOwnerUID))
	require.True(t, fc.executed(`COMMENT ON DATABASE "hs_alpha" IS $1`), fc.execs)
	require.Equal(t, OwnerComment(testOwnerUID), fc.dbComment)
}

// Review 6.4 M4: a database stamped with another UID (or none) is refused
// before the role is touched, so its password is never reset.
func TestEnsure_RefusesDatabaseWithOtherUID_RoleUntouched(t *testing.T) {
	for name, comment := range map[string]string{
		"other uid": OwnerComment("11111111-2222-4333-8444-555555555555"),
		"no stamp":  "",
	} {
		t.Run(name, func(t *testing.T) {
			fc := newFakeConn()
			fc.dbExists, fc.dbOwner, fc.dbComment = true, "hs_alpha", comment
			fc.roleExists, fc.roleConnLimit = true, 8
			p := newTestProvisioner(t, fc.dialer())

			err := p.Ensure(context.Background(), "hs_alpha", GeneratePassword(), testOwnerUID)
			require.ErrorIs(t, err, ErrForeignDatabase)
			require.False(t, fc.touchedRole(), "the role must not be modified: %v", fc.execs)
			require.Empty(t, fc.execs)
		})
	}
}

// Re-review 6.6 NM1: a new role is created and stamped in one
// transaction, before the database is created.
func TestEnsure_StampsRoleInCreateTransaction(t *testing.T) {
	fc := newFakeConn()
	p := newTestProvisioner(t, fc.dialer())

	require.NoError(t, p.Ensure(context.Background(), "hs_alpha", GeneratePassword(), testOwnerUID))
	require.Equal(t, OwnerComment(testOwnerUID), fc.roleComment)

	index := func(prefix string) int {
		for i, sql := range fc.execs {
			if strings.HasPrefix(sql, prefix) {
				return i
			}
		}

		return -1
	}

	begin, create, stamp, commit, db := index("BEGIN"), index("CREATE ROLE"), index("COMMENT ON ROLE"), index("COMMIT"), index("CREATE DATABASE")
	require.True(t, begin >= 0 && begin < create && create < stamp && stamp < commit && commit < db,
		"want BEGIN < CREATE ROLE < COMMENT ON ROLE < COMMIT < CREATE DATABASE: %v", fc.execs)
	require.False(t, fc.executed("ROLLBACK"), fc.execs)
}

// Re-review 6.6 NM1: interrupted between CREATE DATABASE and COMMENT ON
// DATABASE, the next Ensure accepts the unstamped database because its
// owner role carries this UID, and stamps it.
func TestEnsure_RecoversUnstampedDatabaseOwnedByStampedRole(t *testing.T) {
	fc := newFakeConn()
	fc.roleExists, fc.roleConnLimit, fc.roleComment = true, DefaultConnectionLimit, OwnerComment(testOwnerUID)
	fc.dbExists, fc.dbOwner = true, "hs_alpha"
	p := newTestProvisioner(t, fc.dialer())

	require.NoError(t, p.Ensure(context.Background(), "hs_alpha", GeneratePassword(), testOwnerUID))
	require.Equal(t, OwnerComment(testOwnerUID), fc.dbComment)
	require.False(t, fc.executed("CREATE DATABASE"))
}

// Re-review 6.6 NM1: everything that cannot be attributed to this Tenant
// is refused before any statement runs.
func TestEnsure_RefusesUnattributableRoleOrDatabase(t *testing.T) {
	other := OwnerComment("11111111-2222-4333-8444-555555555555")
	ours := OwnerComment(testOwnerUID)

	for name, fc := range map[string]*fakeConn{
		"role stamped other, no database": {roleExists: true, roleComment: other},
		"role unstamped, no database":     {roleExists: true},
		"role stamped other, database ours": {
			roleExists: true, roleComment: other,
			dbExists: true, dbOwner: "hs_alpha", dbComment: ours,
		},
		"unstamped database owned by another role": {
			roleExists: true, roleComment: ours,
			dbExists: true, dbOwner: "mallory",
		},
		"unstamped database, unstamped role": {
			roleExists: true,
			dbExists:   true, dbOwner: "hs_alpha",
		},
		"unstamped database, no role": {dbExists: true, dbOwner: "hs_alpha"},
	} {
		t.Run(name, func(t *testing.T) {
			fc.maxConnections, fc.reserved, fc.roleConnLimit = 100, 3, DefaultConnectionLimit
			p := newTestProvisioner(t, fc.dialer())

			err := p.Ensure(context.Background(), "hs_alpha", GeneratePassword(), testOwnerUID)
			require.ErrorIs(t, err, ErrForeignDatabase)
			require.Empty(t, fc.execs, "nothing may be modified")
		})
	}
}

// Review 6.4 M4: the owning Tenant's own database is reconciled normally;
// a role predating role stamps is stamped (re-review 6.6 NM1).
func TestEnsure_AcceptsSameUID(t *testing.T) {
	fc := newFakeConn()
	fc.dbExists, fc.dbOwner, fc.dbComment = true, "hs_alpha", OwnerComment(testOwnerUID)
	fc.roleExists, fc.roleConnLimit = true, DefaultConnectionLimit
	p := newTestProvisioner(t, fc.dialer())

	require.NoError(t, p.Ensure(context.Background(), "hs_alpha", GeneratePassword(), testOwnerUID))
	require.False(t, fc.executed("CREATE DATABASE"))
	require.False(t, fc.executed("COMMENT ON DATABASE"), "an existing stamp is not rewritten")
	require.True(t, fc.executed(`ALTER ROLE "hs_alpha" WITH PASSWORD $1`))
	require.Equal(t, OwnerComment(testOwnerUID), fc.roleComment, "the unstamped role is stamped")

	fc.execs = nil
	require.NoError(t, p.Ensure(context.Background(), "hs_alpha", GeneratePassword(), testOwnerUID))
	require.False(t, fc.executed("COMMENT ON ROLE"), "an existing role stamp is not rewritten")
}

// stmtKind classifies a recorded statement for order assertions.
func stmtKind(sql string) string {
	switch {
	case sql == capacityLockSQL, sql == sessionLockSQL:
		return "LOCK"
	case sql == sessionUnlockSQL:
		return "UNLOCK"
	case sql == resetRoleSQL:
		return "RESET ROLE"
	case sql == sessionIdentitySQL:
		return "WHOAMI?"
	case sql == terminateDatabaseSessionsSQL, sql == terminateRoleSessionsSQL:
		return "TERMINATE"
	case strings.Contains(sql, "pg_shdepend"):
		return "DEPS?"
	case strings.Contains(sql, "aclexplode"):
		return "ACL?"
	case strings.Contains(sql, "current_setting('max_connections')"):
		return "COUNT"
	case strings.Contains(sql, "pg_roles WHERE rolname = $1"):
		return "ROLE?"
	case strings.Contains(sql, "pg_database"):
		return "DB?"
	}

	fields := strings.Fields(sql)
	if len(fields) >= 2 && (fields[0] == "CREATE" || fields[0] == "COMMENT" || fields[0] == "ALTER") {
		if fields[0] == "COMMENT" {
			return "COMMENT ON " + fields[2]
		}

		return fields[0] + " " + fields[1]
	}

	return fields[0]
}

// kindsBetween returns the statement kinds from the first BEGIN through the
// first COMMIT or ROLLBACK.
func kindsBetween(stmts []string) []string {
	txs := transactions(stmts)
	if len(txs) == 0 {
		return nil
	}

	return txs[0]
}

// transactions returns the statement kinds of every transaction, each from
// its BEGIN through its COMMIT or ROLLBACK.
func transactions(stmts []string) [][]string {
	var (
		out [][]string
		cur []string
	)

	for _, sql := range stmts {
		k := stmtKind(sql)
		if k == "BEGIN" {
			cur = []string{}
		}

		if cur == nil {
			continue
		}

		cur = append(cur, k)

		if k == "COMMIT" || k == "ROLLBACK" {
			out = append(out, cur)
			cur = nil
		}
	}

	return out
}

// Final review (pgprovision): the capacity count and CREATE ROLE run in one
// transaction under the server-wide advisory lock, in this order, so
// concurrent provisioners cannot jointly exceed the connection budget.
func TestEnsure_CapacityCheckSerializedUnderAdvisoryLock(t *testing.T) {
	fc := newFakeConn()
	p := newTestProvisioner(t, fc.dialer())

	require.NoError(t, p.Ensure(context.Background(), "hs_alpha", GeneratePassword(), testOwnerUID))
	require.Equal(t,
		[]string{"BEGIN", "SET", "LOCK", "ROLE?", "COUNT", "CREATE ROLE", "COMMENT ON ROLE", "COMMIT"},
		kindsBetween(fc.stmts), fc.stmts)
	require.Contains(t, capacityLockSQL, "pg_advisory_xact_lock(pg_catalog.hashtext('tenancy.know-me.tools/capacity'))")
}

// Over budget, the refusal happens under the lock and rolls back.
func TestEnsure_CapacityRefusalRollsBackUnderLock(t *testing.T) {
	fc := newFakeConn()
	fc.maxConnections, fc.reserved, fc.tenantRoles = 100, 3, 11
	p := newTestProvisioner(t, fc.dialer())

	err := p.Ensure(context.Background(), "hs_alpha", GeneratePassword(), testOwnerUID)
	require.ErrorIs(t, err, ErrCapacity)
	require.Equal(t, []string{"BEGIN", "SET", "LOCK", "ROLE?", "COUNT", "ROLLBACK"}, kindsBetween(fc.stmts), fc.stmts)
}

// A lock wait beyond lock_timeout is a transient error: nothing is
// created, the transaction is rolled back, and it is not one of the
// permanent refusals.
func TestEnsure_CapacityLockTimeoutIsTransient(t *testing.T) {
	fc := newFakeConn()
	fc.lockErr = &pgconn.PgError{Code: sqlStateLockNotAvailable, Message: "canceling statement due to lock timeout"}
	p := newTestProvisioner(t, fc.dialer())

	err := p.Ensure(context.Background(), "hs_alpha", GeneratePassword(), testOwnerUID)
	require.ErrorIs(t, err, ErrCapacityLockBusy)
	require.NotErrorIs(t, err, ErrCapacity)
	require.False(t, fc.touchedRole())
	require.Equal(t, []string{"BEGIN", "SET", "LOCK", "ROLLBACK"}, kindsBetween(fc.stmts), fc.stmts)
}

// A role another creator made while we waited for the lock is not counted
// against us: the transaction is abandoned and the role's stamp checked.
func TestEnsure_RoleCreatedWhileWaitingForLock(t *testing.T) {
	fc := newFakeConn()
	p := newTestProvisioner(t, fc.dialer())

	// Ensure looks the role up (absent), then the competing creator
	// commits it before our lock is granted.
	lookups := 0
	fc.onRoleLookup = func() {
		lookups++
		if lookups == 2 {
			fc.roleExists, fc.roleConnLimit, fc.roleComment = true, DefaultConnectionLimit, OwnerComment(testOwnerUID)
			fc.tenantRoles = 11 // would fail the capacity check if counted
			fc.maxConnections = 100
		}
	}

	require.NoError(t, p.Ensure(context.Background(), "hs_alpha", GeneratePassword(), testOwnerUID))
	require.Equal(t, []string{"BEGIN", "SET", "LOCK", "ROLE?", "ROLLBACK"}, kindsBetween(fc.stmts), fc.stmts)
	require.False(t, fc.executed("CREATE ROLE"))
}
