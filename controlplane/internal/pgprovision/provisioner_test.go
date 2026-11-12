package pgprovision

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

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

	return &Provisioner{admin: admin, dial: dial}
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
	roleConnLimit  int
	maxConnections int
	reserved       int
	tenantRoles    int

	execs []string
	args  [][]any
}

func newFakeConn() *fakeConn {
	return &fakeConn{maxConnections: 100, reserved: 3}
}

func (f *fakeConn) dialer() dialFunc {
	return func(context.Context, *pgx.ConnConfig) (conn, error) { return f, nil }
}

func (f *fakeConn) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	f.execs = append(f.execs, sql)
	f.args = append(f.args, args)

	switch {
	case strings.HasPrefix(sql, "CREATE ROLE"):
		f.roleExists = true
		f.tenantRoles++
	case strings.HasPrefix(sql, "CREATE DATABASE"):
		f.dbExists = true
		f.dbOwner = strings.Trim(strings.Fields(sql)[2], `"`)
	case strings.HasPrefix(sql, "COMMENT ON DATABASE"):
		f.dbComment, _ = args[1].(string)
	}

	return pgconn.CommandTag{}, nil
}

func (f *fakeConn) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	switch {
	case strings.Contains(sql, "current_setting"):
		return fakeRow{vals: []any{f.maxConnections, f.reserved, f.tenantRoles}}
	case strings.Contains(sql, "pg_database"):
		if !f.dbExists {
			return fakeRow{err: pgx.ErrNoRows}
		}

		return fakeRow{vals: []any{f.dbOwner, f.dbComment}}
	case strings.Contains(sql, "pg_roles WHERE rolname = $1"):
		if !f.roleExists {
			return fakeRow{err: pgx.ErrNoRows}
		}

		return fakeRow{vals: []any{f.roleExtra, f.roleConnLimit}}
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
	return f.executed("CREATE ROLE") || f.executed("ALTER ROLE")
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
	fc.roleExists, fc.roleConnLimit = true, -1 // unlimited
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

	fc.roleExists, fc.roleConnLimit = true, 8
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

// Review 6.4 M4: the owning Tenant's own database is reconciled normally.
func TestEnsure_AcceptsSameUID(t *testing.T) {
	fc := newFakeConn()
	fc.dbExists, fc.dbOwner, fc.dbComment = true, "hs_alpha", OwnerComment(testOwnerUID)
	fc.roleExists, fc.roleConnLimit = true, DefaultConnectionLimit
	p := newTestProvisioner(t, fc.dialer())

	require.NoError(t, p.Ensure(context.Background(), "hs_alpha", GeneratePassword(), testOwnerUID))
	require.False(t, fc.executed("CREATE DATABASE"))
	require.False(t, fc.executed("COMMENT ON DATABASE"), "an existing stamp is not rewritten")
	require.True(t, fc.executed(`ALTER ROLE "hs_alpha" WITH PASSWORD $1`))
}
