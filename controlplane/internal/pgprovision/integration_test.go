package pgprovision

// Integration tests against an ephemeral, real PostgreSQL started with
// ory/dockertest (the library the headscale core already uses for its
// Postgres tests, so no new container tooling enters the repository).
//
// They skip when Docker is unreachable, unless
// CONTROLPLANE_REQUIRE_POSTGRES=1 (set by `make test-postgres` and CI), in
// which case a missing Docker daemon is a failure, so CI can never pass by
// skipping.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/ory/dockertest/v3"
	"github.com/ory/dockertest/v3/docker"
	"github.com/stretchr/testify/require"
)

const (
	// RequirePostgresEnv turns a missing Docker daemon into a failure.
	RequirePostgresEnv = "CONTROLPLANE_REQUIRE_POSTGRES"

	// postgresImageTag matches deploy/overlays/dev.
	postgresImageRepo = "postgres"
	postgresImageTag  = "17.6-alpine"

	adminUser = "admin"

	// sqlStateInsufficientPrivilege is returned when CONNECT is denied.
	sqlStateInsufficientPrivilege = "42501"
	// sqlStateTooManyConnections is returned past a role's CONNECTION LIMIT.
	sqlStateTooManyConnections = "53300"
	// maxTransientRetries bounds retries of transient errors in the
	// concurrency test, as the controller's backoff would.
	maxTransientRetries = 5

	containerTTLSeconds = 600
)

// postgresServer is one container shared by every integration test in the
// package.
type postgresServer struct {
	pool     *dockertest.Pool
	resource *dockertest.Resource
	admin    AdminConfig
}

var (
	serverOnce sync.Once
	server     *postgresServer
	errServer  error
)

func TestMain(m *testing.M) {
	code := m.Run()

	if server != nil {
		if err := server.pool.Purge(server.resource); err != nil {
			fmt.Fprintln(os.Stderr, "purge postgres container:", err)
		}
	}

	os.Exit(code)
}

func requirePostgres(t *testing.T) *postgresServer {
	t.Helper()

	if testing.Short() && os.Getenv(RequirePostgresEnv) != "1" {
		t.Skip("integration test skipped in -short mode")
	}

	serverOnce.Do(func() { server, errServer = startPostgres() })

	if errServer == nil {
		return server
	}

	if os.Getenv(RequirePostgresEnv) == "1" {
		t.Fatalf("postgres container unavailable but %s=1: %v", RequirePostgresEnv, errServer)
	}

	t.Skipf("postgres container unavailable (is Docker running?): %v", errServer)

	return nil
}

func startPostgres() (*postgresServer, error) {
	pool, err := dockertest.NewPool("")
	if err != nil {
		return nil, err
	}

	if err := pool.Client.Ping(); err != nil {
		return nil, err
	}

	adminPassword := GeneratePassword()

	resource, err := pool.RunWithOptions(&dockertest.RunOptions{
		Repository: postgresImageRepo,
		Tag:        postgresImageTag,
		Env: []string{
			"POSTGRES_USER=" + adminUser,
			"POSTGRES_PASSWORD=" + adminPassword,
			"POSTGRES_DB=postgres",
		},
		// Log every statement so the "password never reaches the server"
		// test can inspect the server log.
		// max_connections leaves room for every tenant role the tests
		// create under the capacity check (DefaultConnectionLimit each).
		Cmd: []string{"postgres", "-c", "log_statement=all", "-c", "max_connections=300"},
	}, func(hc *docker.HostConfig) {
		hc.AutoRemove = true
		hc.RestartPolicy = docker.RestartPolicy{Name: "no"}
	})
	if err != nil {
		return nil, err
	}

	s := &postgresServer{pool: pool, resource: resource}

	if err := resource.Expire(containerTTLSeconds); err != nil {
		return nil, errors.Join(err, pool.Purge(resource))
	}

	host, portStr, err := net.SplitHostPort(resource.GetHostPort("5432/tcp"))
	if err != nil {
		return nil, errors.Join(err, pool.Purge(resource))
	}

	port, err := strconv.Atoi(portStr)
	if err != nil {
		return nil, errors.Join(err, pool.Purge(resource))
	}

	s.admin = AdminConfig{
		Host:     host,
		Port:     port,
		User:     adminUser,
		Password: Password(adminPassword),
		SSLMode:  "disable",
		DBName:   "postgres",
	}

	// The image's init phase listens on the Unix socket only, so a TCP
	// connection succeeds only once the final server is up.
	pool.MaxWait = 2 * time.Minute
	if err := pool.Retry(func() error {
		return s.ping(context.Background(), adminUser, s.admin.Password, "postgres")
	}); err != nil {
		return nil, errors.Join(err, pool.Purge(resource))
	}

	return s, nil
}

// ping connects as user to database and runs a trivial query.
func (s *postgresServer) ping(ctx context.Context, user string, password Password, database string) error {
	cfg, err := s.admin.connConfig(user, password, database)
	if err != nil {
		return err
	}

	c, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return err
	}

	defer func() { _ = c.Close(ctx) }()

	var one int

	return c.QueryRow(ctx, "SELECT 1").Scan(&one)
}

// adminQueryInt runs a single-integer query as the admin role.
func (s *postgresServer) adminQueryInt(t *testing.T, sql string, args ...any) int {
	t.Helper()

	ctx := context.Background()

	cfg, err := s.admin.adminConnConfig("postgres")
	require.NoError(t, err)

	c, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)

	defer func() { _ = c.Close(ctx) }()

	var n int
	require.NoError(t, c.QueryRow(ctx, sql, args...).Scan(&n))

	return n
}

// ownerUID is a stable, well-formed Tenant UID per database name.
func ownerUID(name string) string {
	sum := sha256.Sum256([]byte(name))
	h := hex.EncodeToString(sum[:16])

	return h[0:8] + "-" + h[8:12] + "-4" + h[13:16] + "-8" + h[17:20] + "-" + h[20:32]
}

// Spec "Per-tenant role and database": first reconcile, repeated reconcile
// and operator restart (a fresh Provisioner) all succeed, create exactly
// one role and one database, keep the role as owner with no extra
// privilege, and the stored password still authenticates.
func TestIntegrationEnsureIsIdempotent(t *testing.T) {
	s := requirePostgres(t)
	ctx := context.Background()
	password := GeneratePassword()

	require.NoError(t, New(s.admin).Ensure(ctx, "hs_team_a", password, ownerUID("hs_team_a")))
	require.NoError(t, New(s.admin).Ensure(ctx, "hs_team_a", password, ownerUID("hs_team_a")), "repeated reconcile")
	require.NoError(t, New(s.admin).Ensure(ctx, "hs_team_a", password, ownerUID("hs_team_a")), "operator restart")

	require.Equal(t, 1, s.adminQueryInt(t, `SELECT count(*) FROM pg_catalog.pg_roles WHERE rolname = $1`, "hs_team_a"))
	require.Equal(t, 1, s.adminQueryInt(t, `SELECT count(*) FROM pg_catalog.pg_database WHERE datname = $1`, "hs_team_a"))
	require.Equal(t, 1, s.adminQueryInt(t,
		`SELECT count(*) FROM pg_catalog.pg_database d JOIN pg_catalog.pg_roles r ON r.oid = d.datdba
		  WHERE d.datname = $1 AND r.rolname = $1`, "hs_team_a"), "role must own the database")
	require.Equal(t, 1, s.adminQueryInt(t,
		`SELECT count(*) FROM pg_catalog.pg_roles
		  WHERE rolname = $1 AND rolcanlogin
		    AND NOT (rolsuper OR rolcreatedb OR rolcreaterole OR rolreplication OR rolbypassrls)`, "hs_team_a"),
		"role must be LOGIN only")
	require.Equal(t, 0, s.adminQueryInt(t,
		`SELECT count(*) FROM pg_catalog.pg_database WHERE datname = $1 AND has_database_privilege('public', oid, 'CONNECT')`,
		"hs_team_a"), "PUBLIC must not have CONNECT")

	require.NoError(t, s.ping(ctx, "hs_team_a", Password(password), "hs_team_a"), "stored password must authenticate")
}

// A role whose attributes drifted (someone granted CREATEDB) is reset.
func TestIntegrationEnsureResetsDriftedRole(t *testing.T) {
	s := requirePostgres(t)
	ctx := context.Background()
	password := GeneratePassword()

	require.NoError(t, New(s.admin).Ensure(ctx, "hs_drift", password, ownerUID("hs_drift")))

	cfg, err := s.admin.adminConnConfig("postgres")
	require.NoError(t, err)

	c, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)

	_, err = c.Exec(ctx, `ALTER ROLE hs_drift CREATEDB CREATEROLE`)
	require.NoError(t, err)
	require.NoError(t, c.Close(ctx))

	require.NoError(t, New(s.admin).Ensure(ctx, "hs_drift", password, ownerUID("hs_drift")))
	require.Equal(t, 0, s.adminQueryInt(t,
		`SELECT count(*) FROM pg_catalog.pg_roles WHERE rolname = $1 AND (rolcreatedb OR rolcreaterole)`, "hs_drift"))
}

// Spec "Connect restricted to the owning role" (SC-11): alpha's role is
// refused by hs_bravo with a permission error, while the admin role and
// bravo's own role connect.
func TestIntegrationCrossTenantConnectDenied(t *testing.T) {
	s := requirePostgres(t)
	ctx := context.Background()

	alphaPassword := GeneratePassword()
	bravoPassword := GeneratePassword()

	require.NoError(t, New(s.admin).Ensure(ctx, "hs_alpha", alphaPassword, ownerUID("hs_alpha")))
	require.NoError(t, New(s.admin).Ensure(ctx, "hs_bravo", bravoPassword, ownerUID("hs_bravo")))

	// Positive controls first, so a denial below cannot be a setup failure.
	require.NoError(t, s.ping(ctx, "hs_alpha", Password(alphaPassword), "hs_alpha"))
	require.NoError(t, s.ping(ctx, "hs_bravo", Password(bravoPassword), "hs_bravo"))

	t.Run("alpha cannot connect to hs_bravo", func(t *testing.T) {
		err := s.ping(ctx, "hs_alpha", Password(alphaPassword), "hs_bravo")
		require.Error(t, err)

		var pgErr *pgconn.PgError
		require.ErrorAs(t, err, &pgErr, "denial must come from postgres, not the network: %v", err)
		require.Equal(t, sqlStateInsufficientPrivilege, pgErr.Code, pgErr.Message)
	})

	t.Run("bravo cannot connect to hs_alpha", func(t *testing.T) {
		err := s.ping(ctx, "hs_bravo", Password(bravoPassword), "hs_alpha")

		var pgErr *pgconn.PgError
		require.ErrorAs(t, err, &pgErr)
		require.Equal(t, sqlStateInsufficientPrivilege, pgErr.Code)
	})

	t.Run("admin can connect to hs_bravo", func(t *testing.T) {
		require.NoError(t, s.ping(ctx, adminUser, s.admin.Password, "hs_bravo"))
	})
}

// Spec "Tenant database credential Secret" (password never logged): the
// tenant password never reaches the server, so even a log_statement=all
// server log does not contain it, and provisioner errors omit both the
// admin and tenant passwords.
func TestIntegrationPasswordNeverReachesServerOrErrors(t *testing.T) {
	s := requirePostgres(t)
	ctx := context.Background()
	password := GeneratePassword()

	require.NoError(t, New(s.admin).Ensure(ctx, "hs_logcheck", password, ownerUID("hs_logcheck")))

	var logs bytes.Buffer
	require.NoError(t, s.pool.Client.Logs(docker.LogsOptions{
		Context:      ctx,
		Container:    s.resource.Container.ID,
		OutputStream: &logs,
		ErrorStream:  &logs,
		Stdout:       true,
		Stderr:       true,
	}))
	require.Contains(t, logs.String(), "hs_logcheck", "statement logging must be active for this check to mean anything")
	require.NotContains(t, logs.String(), password)

	wrongAdmin := s.admin
	wrongAdmin.Password = Password(GeneratePassword())

	err := New(wrongAdmin).Ensure(ctx, "hs_logcheck", password, ownerUID("hs_logcheck"))
	require.Error(t, err)
	require.NotContains(t, err.Error(), password)
	require.NotContains(t, err.Error(), string(wrongAdmin.Password))
}

// adminExec runs statements as the admin role on database.
func (s *postgresServer) adminExec(t *testing.T, database string, statements ...string) {
	t.Helper()

	ctx := context.Background()

	cfg, err := s.admin.adminConnConfig(database)
	require.NoError(t, err)

	c, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)

	defer func() { _ = c.Close(ctx) }()

	for _, stmt := range statements {
		_, err := c.Exec(ctx, stmt)
		require.NoError(t, err, stmt)
	}
}

// requireSQLState fails unless err is a Postgres error with code.
func requireSQLState(t *testing.T, err error, code string) {
	t.Helper()

	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr, "expected SQLSTATE %s from postgres, got %v", code, err)
	require.Equal(t, code, pgErr.Code, pgErr.Message)
}

// Review 6.4 H3: the k+1th session as a tenant role is refused with
// SQLSTATE 53300 (too_many_connections).
func TestIntegration_ConnectionLimitEnforced(t *testing.T) {
	s := requirePostgres(t)
	ctx := context.Background()
	password := GeneratePassword()

	const limit = 2

	require.NoError(t, New(s.admin, WithConnectionLimit(limit)).Ensure(ctx, "hs_connlimit", password, ownerUID("hs_connlimit")))
	require.Equal(t, limit, s.adminQueryInt(t, `SELECT rolconnlimit FROM pg_catalog.pg_roles WHERE rolname = $1`, "hs_connlimit"))

	cfg, err := s.admin.connConfig("hs_connlimit", Password(password), "hs_connlimit")
	require.NoError(t, err)

	for range limit {
		c, err := pgx.ConnectConfig(ctx, cfg)
		require.NoError(t, err)

		t.Cleanup(func() { _ = c.Close(ctx) })
	}

	_, err = pgx.ConnectConfig(ctx, cfg)
	requireSQLState(t, err, sqlStateTooManyConnections)
}

// Review 6.4 M2: a tenant role cannot open the maintenance database, and a
// table planted in template1 does not appear in tenant databases.
func TestIntegration_TenantRoleCannotConnectToPostgresDB(t *testing.T) {
	s := requirePostgres(t)
	ctx := context.Background()
	password := GeneratePassword()

	// Schema-qualified: admin sessions pin search_path=pg_catalog (R-02).
	s.adminExec(t, "template1", "CREATE TABLE IF NOT EXISTS public.template1_canary (id int)")
	t.Cleanup(func() { s.adminExec(t, "template1", "DROP TABLE IF EXISTS public.template1_canary") })

	require.NoError(t, New(s.admin).Ensure(ctx, "hs_maint", password, ownerUID("hs_maint")))
	require.NoError(t, s.ping(ctx, "hs_maint", Password(password), "hs_maint"), "positive control")

	requireSQLState(t, s.ping(ctx, "hs_maint", Password(password), "postgres"), sqlStateInsufficientPrivilege)
	requireSQLState(t, s.ping(ctx, "hs_maint", Password(password), "template1"), sqlStateInsufficientPrivilege)

	cfg, err := s.admin.adminConnConfig("hs_maint")
	require.NoError(t, err)

	c, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)

	defer func() { _ = c.Close(ctx) }()

	var planted int
	require.NoError(t, c.QueryRow(ctx,
		`SELECT count(*) FROM pg_catalog.pg_class WHERE relname = 'template1_canary'`).Scan(&planted))
	require.Zero(t, planted, "hs_* databases must be copied from template0")
}

// Review 6.4 M4: a database stamped with another Tenant UID is refused and
// its role password is not reset; the owning UID is accepted.
func TestIntegration_ForeignUIDRefusedRoleUntouched(t *testing.T) {
	s := requirePostgres(t)
	ctx := context.Background()
	original := GeneratePassword()

	require.NoError(t, New(s.admin).Ensure(ctx, "hs_reused", original, ownerUID("hs_reused")))

	err := New(s.admin).Ensure(ctx, "hs_reused", GeneratePassword(), ownerUID("another tenant object"))
	require.ErrorIs(t, err, ErrForeignDatabase)
	require.NoError(t, s.ping(ctx, "hs_reused", Password(original), "hs_reused"), "the role password must be unchanged")

	require.NoError(t, New(s.admin).Ensure(ctx, "hs_reused", original, ownerUID("hs_reused")))
}

// Re-review 6.6 NM1: the role is stamped when created; a database whose
// stamp was lost (interrupted between CREATE DATABASE and COMMENT) is
// recovered because its owner role carries the UID; an unstamped role and
// database (as left by an operator that did not stamp roles) are refused
// until an operator stamps the role, after which the database is stamped.
func TestIntegration_RoleStampRecoversUnstampedDatabase(t *testing.T) {
	s := requirePostgres(t)
	ctx := context.Background()
	password := GeneratePassword()
	uid := ownerUID("hs_nm1")

	require.NoError(t, New(s.admin).Ensure(ctx, "hs_nm1", password, uid))
	require.Equal(t, 1, s.adminQueryInt(t,
		`SELECT count(*) FROM pg_catalog.pg_roles WHERE rolname = $1 AND shobj_description(oid, 'pg_authid') = $2`,
		"hs_nm1", OwnerComment(uid)), "role stamped on create")

	s.adminExec(t, "postgres", `COMMENT ON DATABASE hs_nm1 IS NULL`)
	require.NoError(t, New(s.admin).Ensure(ctx, "hs_nm1", password, uid), "interrupted stamp is recovered")
	require.Equal(t, 1, s.adminQueryInt(t,
		`SELECT count(*) FROM pg_catalog.pg_database WHERE datname = $1 AND shobj_description(oid, 'pg_database') = $2`,
		"hs_nm1", OwnerComment(uid)), "database re-stamped")

	// Pre-stamp upgrade state: neither role nor database stamped.
	s.adminExec(t, "postgres", `COMMENT ON DATABASE hs_nm1 IS NULL`, `COMMENT ON ROLE hs_nm1 IS NULL`)

	err := New(s.admin).Ensure(ctx, "hs_nm1", GeneratePassword(), uid)
	require.ErrorIs(t, err, ErrForeignDatabase)
	require.NoError(t, s.ping(ctx, "hs_nm1", Password(password), "hs_nm1"), "the refused role keeps its password")

	// Documented upgrade step: stamp the role by hand.
	s.adminExec(t, "postgres", `COMMENT ON ROLE hs_nm1 IS '`+OwnerComment(uid)+`'`)
	require.NoError(t, New(s.admin).Ensure(ctx, "hs_nm1", password, uid))
	require.Equal(t, 1, s.adminQueryInt(t,
		`SELECT count(*) FROM pg_catalog.pg_database WHERE datname = $1 AND shobj_description(oid, 'pg_database') = $2`,
		"hs_nm1", OwnerComment(uid)))
}

// capacityLimitFor picks a per-role connection limit at which exactly
// allowed more tenant roles fit in budget next to existing ones.
func capacityLimitFor(t *testing.T, existing, allowed, budget int) int {
	t.Helper()

	for limit := budget; limit >= MinConnectionLimit; limit-- {
		if (existing+allowed)*limit <= budget && (existing+allowed+1)*limit > budget {
			return limit
		}
	}

	t.Fatalf("no connection limit admits exactly %d more roles next to %d in a budget of %d", allowed, existing, budget)

	return 0
}

// Final review (pgprovision): concurrent provisioners (operator replicas)
// creating different tenant roles are serialized by the capacity advisory
// lock, so exactly the roles the budget allows are created and the rest
// are refused with ErrCapacity; none slip past a stale count.
func TestIntegration_ConcurrentProvisionersRespectCapacity(t *testing.T) {
	s := requirePostgres(t)
	ctx := context.Background()

	const (
		provisioners = 6
		allowed      = 2
	)

	maxConns := s.adminQueryInt(t, `SELECT current_setting('max_connections')::int`)
	reserved := s.adminQueryInt(t, `SELECT current_setting('superuser_reserved_connections')::int`)
	budget := maxConns - reserved - capacityHeadroom
	existing := s.adminQueryInt(t, `SELECT count(*)::int FROM pg_catalog.pg_roles WHERE rolname LIKE 'hs\_%'`)
	limit := capacityLimitFor(t, existing, allowed, budget)

	names := make([]string, provisioners)
	for i := range names {
		names[i] = fmt.Sprintf("hs_cap_race_%d", i)
	}

	// Leave the shared server's budget as it was for the other tests.
	t.Cleanup(func() {
		for _, name := range names {
			ident := pgx.Identifier{name}.Sanitize()
			s.adminExec(t, "postgres", "DROP DATABASE IF EXISTS "+ident, "DROP ROLE IF EXISTS "+ident)
		}
	})

	start := make(chan struct{})
	errs := make([]error, provisioners)

	var wg sync.WaitGroup

	for i, name := range names {
		wg.Go(func() {
			<-start

			password := GeneratePassword()

			// The PUBLIC revoke is serialized under the provisioning lock
			// (D-01), so XX000 is not expected; the retry only mirrors the
			// controller's backoff for transient errors and is pinned to
			// zero by TestIntegration_ConcurrentProvisioningNoConcurrentUpdateError.
			// Capacity refusals are never retried.
			for range maxTransientRetries {
				errs[i] = New(s.admin, WithConnectionLimit(limit)).Ensure(ctx, name, password, ownerUID(name))
				if !hasSQLState(errs[i], sqlStateInternalError) {
					break
				}
			}
		})
	}

	close(start)
	wg.Wait()

	succeeded := 0

	for i, err := range errs {
		if err == nil {
			succeeded++

			continue
		}

		require.ErrorIs(t, err, ErrCapacity, "provisioner %d", i)
	}

	require.Equal(t, allowed, succeeded, "errors: %v", errs)
	require.Equal(t, existing+allowed,
		s.adminQueryInt(t, `SELECT count(*)::int FROM pg_catalog.pg_roles WHERE rolname LIKE 'hs\_%'`),
		"only budget-allowed roles exist")
	require.Equal(t, allowed,
		s.adminQueryInt(t, `SELECT count(*)::int FROM pg_catalog.pg_roles WHERE rolname LIKE 'hs\_cap\_race\_%'`))
}

// holdProvisioningLock takes the provisioning advisory lock in a separate
// admin session and returns a function that releases it.
func (s *postgresServer) holdProvisioningLock(t *testing.T) func() {
	t.Helper()

	ctx := context.Background()

	cfg, err := s.admin.adminConnConfig("postgres")
	require.NoError(t, err)

	c, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)

	// A session-level lock on the same key conflicts with the
	// provisioner's transaction-level lock.
	_, err = c.Exec(ctx, "SELECT pg_catalog.pg_advisory_lock(pg_catalog.hashtext('"+capacityLockName+"'))")
	require.NoError(t, err)

	var once sync.Once

	release := func() {
		once.Do(func() { _ = c.Close(ctx) }) // closing the session releases the lock
	}
	t.Cleanup(release)

	return release
}

// W-13 "Lock held by another session" and "Deadline-free context still
// bounded": with the provisioning lock held elsewhere, Ensure returns the
// lock-busy error within the reconcile deadline, or within the default
// bound when the context has none; it never blocks and never succeeds.
func TestIntegration_LockWaitBounded(t *testing.T) {
	s := requirePostgres(t)

	release := s.holdProvisioningLock(t)

	t.Run("reconcile deadline", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()

		start := time.Now()
		err := New(s.admin).Ensure(ctx, "hs_lockwait_a", GeneratePassword(), ownerUID("hs_lockwait_a"))
		require.ErrorIs(t, err, ErrCapacityLockBusy)
		require.Less(t, time.Since(start), 3*time.Second)
	})

	t.Run("no deadline uses the default bound", func(t *testing.T) {
		start := time.Now()
		err := New(s.admin, WithLockWait(time.Second)).Ensure(context.Background(),
			"hs_lockwait_b", GeneratePassword(), ownerUID("hs_lockwait_b"))
		require.ErrorIs(t, err, ErrCapacityLockBusy)
		require.Less(t, time.Since(start), 3*time.Second)
	})

	require.Zero(t, s.adminQueryInt(t,
		`SELECT count(*)::int FROM pg_catalog.pg_roles WHERE rolname LIKE 'hs\_lockwait\_%'`),
		"nothing is created while the lock is held")

	// Positive control: once the lock is released the same call converges.
	release()
	t.Cleanup(func() {
		s.adminExec(t, "postgres", `DROP DATABASE IF EXISTS hs_lockwait_a`, `DROP ROLE IF EXISTS hs_lockwait_a`)
	})
	require.NoError(t, New(s.admin, WithConnectionLimit(MinConnectionLimit)).Ensure(context.Background(),
		"hs_lockwait_a", GeneratePassword(), ownerUID("hs_lockwait_a")))
}

// D-01 "Concurrent provisioning": five tenants provisioned at once against
// one server all succeed on the first attempt; the PUBLIC revoke is
// serialized under the provisioning lock, so no XX000 reaches the caller.
func TestIntegration_ConcurrentProvisioningNoConcurrentUpdateError(t *testing.T) {
	s := requirePostgres(t)
	ctx := context.Background()

	const tenants = 5

	names := make([]string, tenants)
	for i := range names {
		names[i] = fmt.Sprintf("hs_d01_%d", i)
	}

	t.Cleanup(func() {
		for _, name := range names {
			ident := pgx.Identifier{name}.Sanitize()
			s.adminExec(t, "postgres", "DROP DATABASE IF EXISTS "+ident, "DROP ROLE IF EXISTS "+ident)
		}
	})

	start := make(chan struct{})
	errs := make([]error, tenants)

	var wg sync.WaitGroup

	for i, name := range names {
		wg.Go(func() {
			<-start

			// No retry here: the controller's backoff must not be needed.
			errs[i] = New(s.admin, WithConnectionLimit(MinConnectionLimit)).
				Ensure(ctx, name, GeneratePassword(), ownerUID(name))
		})
	}

	close(start)
	wg.Wait()

	for i, err := range errs {
		require.NoError(t, err, "tenant %s", names[i])
		require.False(t, hasSQLState(err, sqlStateInternalError))
	}

	require.Equal(t, tenants, s.adminQueryInt(t,
		`SELECT count(*)::int FROM pg_catalog.pg_database
		  WHERE datname LIKE 'hs\_d01\_%' AND NOT has_database_privilege('public', oid, 'CONNECT')`))
}

// W-15 "Explicit cross-tenant grant removed": an out-of-band GRANT CONNECT
// to another tenant's role is revoked by the next Ensure of the database's
// tenant; the owner and the admin still connect.
func TestIntegration_ExplicitCrossTenantGrantRemoved(t *testing.T) {
	s := requirePostgres(t)
	ctx := context.Background()

	alphaPassword := GeneratePassword()
	bravoPassword := GeneratePassword()

	require.NoError(t, New(s.admin).Ensure(ctx, "hs_w15_alpha", alphaPassword, ownerUID("hs_w15_alpha")))
	require.NoError(t, New(s.admin).Ensure(ctx, "hs_w15_bravo", bravoPassword, ownerUID("hs_w15_bravo")))

	s.adminExec(t, "postgres",
		`GRANT CONNECT ON DATABASE hs_w15_bravo TO hs_w15_alpha`,
		`GRANT TEMPORARY ON DATABASE hs_w15_bravo TO hs_w15_alpha`)

	// Positive control: the planted grant really lets alpha in.
	require.NoError(t, s.ping(ctx, "hs_w15_alpha", Password(alphaPassword), "hs_w15_bravo"))

	require.NoError(t, New(s.admin).Ensure(ctx, "hs_w15_bravo", bravoPassword, ownerUID("hs_w15_bravo")))

	requireSQLState(t, s.ping(ctx, "hs_w15_alpha", Password(alphaPassword), "hs_w15_bravo"), sqlStateInsufficientPrivilege)
	require.NoError(t, s.ping(ctx, "hs_w15_bravo", Password(bravoPassword), "hs_w15_bravo"), "owner still connects")
	require.NoError(t, s.ping(ctx, adminUser, s.admin.Password, "hs_w15_bravo"), "admin still connects")
	require.Zero(t, s.adminQueryInt(t,
		`SELECT count(*)::int FROM pg_catalog.pg_database
		  WHERE datname = 'hs_w15_bravo' AND has_database_privilege('hs_w15_alpha', oid, 'TEMPORARY')`),
		"TEMPORARY is revoked too")
}

// dropCount counts databases plus roles named name.
func (s *postgresServer) dropCount(t *testing.T, name string) int {
	t.Helper()

	return s.adminQueryInt(t, `SELECT (SELECT count(*) FROM pg_catalog.pg_database WHERE datname = $1)::int
	                                + (SELECT count(*) FROM pg_catalog.pg_roles WHERE rolname = $1)::int`, name)
}

// Spec "Owned objects dropped" and "Other tenants unaffected": with a
// session connected to hs_drop_gamma, Drop terminates it and removes the
// database and role; hs_drop_alpha survives and its role still connects. A
// second Drop is a no-op ("Already absent").
func TestIntegration_DropOwnedTerminatesSessionsAndDrops(t *testing.T) {
	s := requirePostgres(t)
	ctx := context.Background()

	alphaPassword := GeneratePassword()
	gammaPassword := GeneratePassword()

	t.Cleanup(func() {
		s.adminExec(t, "postgres", `DROP DATABASE IF EXISTS hs_drop_alpha`, `DROP ROLE IF EXISTS hs_drop_alpha`)
	})

	require.NoError(t, New(s.admin).Ensure(ctx, "hs_drop_alpha", alphaPassword, ownerUID("hs_drop_alpha")))
	require.NoError(t, New(s.admin).Ensure(ctx, "hs_drop_gamma", gammaPassword, ownerUID("hs_drop_gamma")))

	cfg, err := s.admin.connConfig("hs_drop_gamma", Password(gammaPassword), "hs_drop_gamma")
	require.NoError(t, err)

	session, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)

	t.Cleanup(func() { _ = session.Close(ctx) })

	_, err = session.Exec(ctx, "SELECT 1")
	require.NoError(t, err, "positive control: the tenant session is live")

	res, err := New(s.admin).Drop(ctx, "hs_drop_gamma", ownerUID("hs_drop_gamma"))
	require.NoError(t, err)
	require.Equal(t, DropResult{DatabaseDropped: true, RoleDropped: true}, res)

	_, err = session.Exec(ctx, "SELECT 1")
	require.Error(t, err, "the tenant session was terminated")
	require.Zero(t, s.dropCount(t, "hs_drop_gamma"), "database and role are gone")

	require.Equal(t, 2, s.dropCount(t, "hs_drop_alpha"), "another tenant's database and role remain")
	require.NoError(t, s.ping(ctx, "hs_drop_alpha", Password(alphaPassword), "hs_drop_alpha"))

	res, err = New(s.admin).Drop(ctx, "hs_drop_gamma", ownerUID("hs_drop_gamma"))
	require.NoError(t, err, "already absent")
	require.Equal(t, DropResult{}, res)
}

// Spec "Foreign or unstamped objects skipped": objects stamped with another
// UID, and objects with no stamp at all, survive and are reported skipped,
// not as an error; the foreign role still connects.
func TestIntegration_DropSkipsNotOwned(t *testing.T) {
	s := requirePostgres(t)
	ctx := context.Background()
	password := GeneratePassword()

	t.Cleanup(func() {
		s.adminExec(t, "postgres",
			`DROP DATABASE IF EXISTS hs_drop_foreign`, `DROP ROLE IF EXISTS hs_drop_foreign`,
			`DROP DATABASE IF EXISTS hs_drop_bare`, `DROP ROLE IF EXISTS hs_drop_bare`)
	})

	require.NoError(t, New(s.admin).Ensure(ctx, "hs_drop_foreign", password, ownerUID("hs_drop_foreign")))

	res, err := New(s.admin).Drop(ctx, "hs_drop_foreign", ownerUID("another tenant object"))
	require.NoError(t, err)
	require.Equal(t, DropResult{DatabaseSkippedNotOwned: true, RoleSkippedNotOwned: true}, res)
	require.Equal(t, 2, s.dropCount(t, "hs_drop_foreign"))
	require.NoError(t, s.ping(ctx, "hs_drop_foreign", Password(password), "hs_drop_foreign"))

	s.adminExec(t, "postgres", `CREATE ROLE hs_drop_bare LOGIN`, `CREATE DATABASE hs_drop_bare OWNER hs_drop_bare`)

	res, err = New(s.admin).Drop(ctx, "hs_drop_bare", ownerUID("hs_drop_bare"))
	require.NoError(t, err)
	require.Equal(t, DropResult{DatabaseSkippedNotOwned: true, RoleSkippedNotOwned: true}, res)
	require.Equal(t, 2, s.dropCount(t, "hs_drop_bare"))
}

// An out-of-band grant to the tenant role on another tenant's database
// does not block the drop (DROP OWNED revokes it).
func TestIntegration_DropRevokesCrossTenantGrant(t *testing.T) {
	s := requirePostgres(t)
	ctx := context.Background()

	t.Cleanup(func() {
		s.adminExec(t, "postgres",
			`DROP DATABASE IF EXISTS hs_drop_host`, `DROP ROLE IF EXISTS hs_drop_host`,
			`DROP DATABASE IF EXISTS hs_drop_guest`, `DROP ROLE IF EXISTS hs_drop_guest`)
	})

	require.NoError(t, New(s.admin).Ensure(ctx, "hs_drop_host", GeneratePassword(), ownerUID("hs_drop_host")))
	require.NoError(t, New(s.admin).Ensure(ctx, "hs_drop_guest", GeneratePassword(), ownerUID("hs_drop_guest")))
	s.adminExec(t, "postgres", `GRANT CONNECT ON DATABASE hs_drop_host TO hs_drop_guest`)

	res, err := New(s.admin).Drop(ctx, "hs_drop_guest", ownerUID("hs_drop_guest"))
	require.NoError(t, err)
	require.Equal(t, DropResult{DatabaseDropped: true, RoleDropped: true}, res)
	require.Zero(t, s.dropCount(t, "hs_drop_guest"))
	require.Equal(t, 2, s.dropCount(t, "hs_drop_host"))
}

// Spec "Lock timeout surfaced": with the provisioning lock held elsewhere,
// Drop returns ErrCapacityLockBusy within the bound and drops nothing; once
// the lock is free the same Drop succeeds.
func TestIntegration_DropLockTimeoutSurfaced(t *testing.T) {
	s := requirePostgres(t)
	ctx := context.Background()

	t.Cleanup(func() {
		s.adminExec(t, "postgres", `DROP DATABASE IF EXISTS hs_drop_locked`, `DROP ROLE IF EXISTS hs_drop_locked`)
	})

	require.NoError(t, New(s.admin).Ensure(ctx, "hs_drop_locked", GeneratePassword(), ownerUID("hs_drop_locked")))

	release := s.holdProvisioningLock(t)

	deadlineCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	start := time.Now()
	res, err := New(s.admin).Drop(deadlineCtx, "hs_drop_locked", ownerUID("hs_drop_locked"))
	require.ErrorIs(t, err, ErrCapacityLockBusy)
	require.Less(t, time.Since(start), 3*time.Second)
	require.Equal(t, DropResult{}, res)
	require.Equal(t, 2, s.dropCount(t, "hs_drop_locked"), "nothing is dropped while the lock is held")

	release()

	res, err = New(s.admin).Drop(ctx, "hs_drop_locked", ownerUID("hs_drop_locked"))
	require.NoError(t, err)
	require.Equal(t, DropResult{DatabaseDropped: true, RoleDropped: true}, res)
}

// tenantExec runs statements as tenant role user on database.
func (s *postgresServer) tenantExec(t *testing.T, user, password, database string, statements ...string) {
	t.Helper()

	ctx := context.Background()

	cfg, err := s.admin.connConfig(user, Password(password), database)
	require.NoError(t, err)

	c, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)

	defer func() { _ = c.Close(ctx) }()

	for _, stmt := range statements {
		_, err := c.Exec(ctx, stmt)
		require.NoError(t, err, stmt)
	}
}

// Threat model L4: another tenant's owner role grants, inside its own
// database, a table privilege to this tenant's role. DROP OWNED in the
// maintenance database does not revoke that grant, so without visiting
// the granting database DROP ROLE fails with 2BP01 on every retry. Drop
// revokes it there and the role is dropped; the other tenant keeps its
// database, role and table.
func TestIntegration_DropRevokesGrantInsideAnotherDatabase(t *testing.T) {
	s := requirePostgres(t)
	ctx := context.Background()
	hostPassword := GeneratePassword()

	t.Cleanup(func() {
		s.adminExec(t, "postgres",
			`DROP DATABASE IF EXISTS hs_l4_host`, `DROP ROLE IF EXISTS hs_l4_host`,
			`DROP DATABASE IF EXISTS hs_l4_guest`, `DROP ROLE IF EXISTS hs_l4_guest`)
	})

	require.NoError(t, New(s.admin).Ensure(ctx, "hs_l4_host", hostPassword, ownerUID("hs_l4_host")))
	require.NoError(t, New(s.admin).Ensure(ctx, "hs_l4_guest", GeneratePassword(), ownerUID("hs_l4_guest")))

	s.tenantExec(t, "hs_l4_host", hostPassword, "hs_l4_host",
		`CREATE TABLE leak (id int)`,
		`GRANT SELECT ON leak TO hs_l4_guest`)

	dependencies := `SELECT count(*)::int FROM pg_catalog.pg_shdepend s
	                   JOIN pg_catalog.pg_database d ON d.oid = s.dbid
	                  WHERE d.datname = 'hs_l4_host'
	                    AND s.refobjid = (SELECT oid FROM pg_catalog.pg_roles WHERE rolname = 'hs_l4_guest')`
	require.Positive(t, s.adminQueryInt(t, dependencies), "positive control: the grant is recorded in hs_l4_host")

	res, err := New(s.admin).Drop(ctx, "hs_l4_guest", ownerUID("hs_l4_guest"))
	require.NoError(t, err)
	require.Equal(t, DropResult{DatabaseDropped: true, RoleDropped: true}, res)
	require.Zero(t, s.dropCount(t, "hs_l4_guest"), "database and role are gone")

	require.Equal(t, 2, s.dropCount(t, "hs_l4_host"), "the granting tenant is untouched")
	s.tenantExec(t, "hs_l4_host", hostPassword, "hs_l4_host", `SELECT count(*) FROM leak`)
}

// Threat model L3: the tenant role, owner of its database, nulls the
// database stamp. The purge still drops the database (attributed through
// the role stamp, which the tenant cannot forge) and the role. A stamp
// forged to name another Tenant no longer wedges the purge (security
// review R-01, SEC-10b): the database is dropped and the forgery reported.
func TestIntegration_DropDatabaseWithTamperedStamp(t *testing.T) {
	s := requirePostgres(t)
	ctx := context.Background()

	t.Cleanup(func() {
		s.adminExec(t, "postgres",
			`DROP DATABASE IF EXISTS hs_l3_nulled`, `DROP ROLE IF EXISTS hs_l3_nulled`,
			`DROP DATABASE IF EXISTS hs_l3_forged`, `DROP ROLE IF EXISTS hs_l3_forged`)
	})

	nulledPassword := GeneratePassword()
	require.NoError(t, New(s.admin).Ensure(ctx, "hs_l3_nulled", nulledPassword, ownerUID("hs_l3_nulled")))
	s.tenantExec(t, "hs_l3_nulled", nulledPassword, "hs_l3_nulled", `COMMENT ON DATABASE hs_l3_nulled IS NULL`)

	res, err := New(s.admin).Drop(ctx, "hs_l3_nulled", ownerUID("hs_l3_nulled"))
	require.NoError(t, err)
	require.Equal(t, DropResult{DatabaseDropped: true, RoleDropped: true, DatabaseAttributedByRole: true}, res)
	require.Zero(t, s.dropCount(t, "hs_l3_nulled"))

	forgedPassword := GeneratePassword()
	require.NoError(t, New(s.admin).Ensure(ctx, "hs_l3_forged", forgedPassword, ownerUID("hs_l3_forged")))
	s.tenantExec(t, "hs_l3_forged", forgedPassword, "hs_l3_forged",
		`COMMENT ON DATABASE hs_l3_forged IS '`+OwnerComment(ownerUID("another tenant object"))+`'`)

	res, err = New(s.admin).Drop(ctx, "hs_l3_forged", ownerUID("hs_l3_forged"))
	require.NoError(t, err)
	require.Equal(t, DropResult{
		DatabaseDropped: true, RoleDropped: true, DatabaseAttributedByRole: true, DatabaseStampForged: true,
	}, res)
	require.Zero(t, s.dropCount(t, "hs_l3_forged"), "database and role are gone")
}

// Threat model L6: DisableLogin makes the stamped role unable to log in,
// is idempotent, and leaves a role stamped for another Tenant alone.
func TestIntegration_DisableLogin(t *testing.T) {
	s := requirePostgres(t)
	ctx := context.Background()
	password := GeneratePassword()

	t.Cleanup(func() {
		s.adminExec(t, "postgres", `DROP DATABASE IF EXISTS hs_l6`, `DROP ROLE IF EXISTS hs_l6`)
	})

	require.NoError(t, New(s.admin).Ensure(ctx, "hs_l6", password, ownerUID("hs_l6")))
	require.NoError(t, s.ping(ctx, "hs_l6", Password(password), "hs_l6"), "positive control")

	disabled, err := New(s.admin).DisableLogin(ctx, "hs_l6", ownerUID("another tenant object"))
	require.NoError(t, err)
	require.False(t, disabled)
	require.NoError(t, s.ping(ctx, "hs_l6", Password(password), "hs_l6"), "a foreign UID changes nothing")

	for range 2 {
		disabled, err = New(s.admin).DisableLogin(ctx, "hs_l6", ownerUID("hs_l6"))
		require.NoError(t, err)
		require.True(t, disabled)
	}

	requireSQLState(t, s.ping(ctx, "hs_l6", Password(password), "hs_l6"), "28000")

	res, err := New(s.admin).Drop(ctx, "hs_l6", ownerUID("hs_l6"))
	require.NoError(t, err)
	require.Equal(t, DropResult{DatabaseDropped: true, RoleDropped: true}, res)
}

// adminQueryBool runs a single-boolean query as the admin role.
func (s *postgresServer) adminQueryBool(t *testing.T, sql string, args ...any) bool {
	t.Helper()

	return s.adminQueryInt(t, "SELECT ("+sql+")::int", args...) == 1
}

// l4Pair provisions a host tenant that grants a table privilege inside its
// own database to a guest tenant (threat model L4) and returns the host's
// password. Cleanup drops both (DROP DATABASE needs no ALLOW_CONNECTIONS).
func (s *postgresServer) l4Pair(t *testing.T, host, guest string) string {
	t.Helper()

	ctx := context.Background()
	hostPassword := GeneratePassword()

	t.Cleanup(func() {
		s.adminExec(t, "postgres",
			`DROP DATABASE IF EXISTS `+host, `DROP ROLE IF EXISTS `+host,
			`DROP DATABASE IF EXISTS `+guest, `DROP ROLE IF EXISTS `+guest)
	})

	require.NoError(t, New(s.admin).Ensure(ctx, host, hostPassword, ownerUID(host)))
	require.NoError(t, New(s.admin).Ensure(ctx, guest, GeneratePassword(), ownerUID(guest)))

	s.tenantExec(t, host, hostPassword, host,
		`CREATE TABLE leak (id int)`,
		`GRANT SELECT ON leak TO `+guest)

	return hostPassword
}

// Security review R-02 (a), SEC-11b: after granting to the guest role, the
// host tenant makes its database refuse connections. Without a fix the
// database drops out of the dependency list and DROP ROLE fails with 2BP01
// on every retry. Drop opens it as the admin, revokes the grant, closes it
// again and drops the guest; the host keeps its table, and its database
// still refuses connections.
func TestIntegration_DropRevokesGrantInDatabaseRefusingConnections(t *testing.T) {
	s := requirePostgres(t)
	ctx := context.Background()
	hostPassword := s.l4Pair(t, "hs_r02a_host", "hs_r02a_guest")

	// PostgreSQL refuses ALLOW_CONNECTIONS false on the session's own
	// database (SQLSTATE 22023) and the tenant role may connect to no other
	// database, so the admin sets the state the tenant is assumed to reach.
	s.adminExec(t, "postgres", `ALTER DATABASE hs_r02a_host ALLOW_CONNECTIONS false`)
	require.False(t, s.adminQueryBool(t,
		`SELECT datallowconn FROM pg_catalog.pg_database WHERE datname = 'hs_r02a_host'`),
		"positive control: the host database refuses connections")

	res, err := New(s.admin).Drop(ctx, "hs_r02a_guest", ownerUID("hs_r02a_guest"))
	require.NoError(t, err)
	require.Equal(t, DropResult{
		DatabaseDropped: true, RoleDropped: true,
		ReopenedDatabases: []ReopenedDatabase{{Name: "hs_r02a_host", Restored: true}},
	}, res)
	require.Zero(t, s.dropCount(t, "hs_r02a_guest"), "database and role are gone")

	require.False(t, s.adminQueryBool(t,
		`SELECT datallowconn FROM pg_catalog.pg_database WHERE datname = 'hs_r02a_host'`),
		"the host database refuses connections again")
	require.Equal(t, 2, s.dropCount(t, "hs_r02a_host"), "the host tenant is untouched")

	s.adminExec(t, "postgres", `ALTER DATABASE hs_r02a_host ALLOW_CONNECTIONS true`)
	s.tenantExec(t, "hs_r02a_host", hostPassword, "hs_r02a_host", `SELECT count(*) FROM leak`)
}

// Security review R-02 (b), SEC-11b: after granting to the guest role, the
// host tenant sets default_transaction_read_only = on for its database.
// That default would apply to the admin's session there and fail DROP
// OWNED; the admin's pinned startup parameters override it. The guest is
// dropped and the host's setting is left as the host set it.
func TestIntegration_DropIgnoresReadOnlyDefaultOnGrantorDatabase(t *testing.T) {
	s := requirePostgres(t)
	ctx := context.Background()
	hostPassword := s.l4Pair(t, "hs_r02b_host", "hs_r02b_guest")

	s.tenantExec(t, "hs_r02b_host", hostPassword, "hs_r02b_host",
		`ALTER DATABASE hs_r02b_host SET default_transaction_read_only = on`,
		`ALTER DATABASE hs_r02b_host SET search_path = leak_schema, public`)

	readOnlySetting := `SELECT count(*)::int FROM pg_catalog.pg_db_role_setting rs
	                      JOIN pg_catalog.pg_database d ON d.oid = rs.setdatabase
	                     WHERE d.datname = 'hs_r02b_host' AND rs.setrole = 0
	                       AND 'default_transaction_read_only=on' = ANY (rs.setconfig)`
	require.Equal(t, 1, s.adminQueryInt(t, readOnlySetting), "positive control: the read-only default is set")

	unpinned, err := s.admin.connConfig(s.admin.User, s.admin.Password, "hs_r02b_host")
	require.NoError(t, err)

	c, err := pgx.ConnectConfig(ctx, unpinned)
	require.NoError(t, err)

	_, err = c.Exec(ctx, `REVOKE SELECT ON public.leak FROM hs_r02b_guest`)
	_ = c.Close(ctx)

	requireSQLState(t, err, "25006") // read_only_sql_transaction: the attack works on an unpinned session

	res, err := New(s.admin).Drop(ctx, "hs_r02b_guest", ownerUID("hs_r02b_guest"))
	require.NoError(t, err)
	require.Equal(t, DropResult{DatabaseDropped: true, RoleDropped: true}, res)
	require.Zero(t, s.dropCount(t, "hs_r02b_guest"), "database and role are gone")

	require.Equal(t, 1, s.adminQueryInt(t, readOnlySetting), "the host's own setting is unchanged")
	require.Equal(t, 2, s.dropCount(t, "hs_r02b_host"), "the host tenant is untouched")
}

// Security review RR-01, SEC-15 role: after granting to the guest role, the
// host tenant sets role = its own role as its database's default. The
// admin, a member of every role, would assume it at session start there,
// and DROP OWNED BY the guest would be denied. Drop's admin session runs
// SET ROLE NONE and checks current_user = session_user first, so the guest
// is dropped; the host's setting is left as the host set it.
func TestIntegration_DropResetsRoleDefaultOnGrantorDatabase(t *testing.T) {
	s := requirePostgres(t)
	ctx := context.Background()
	hostPassword := s.l4Pair(t, "hs_rr01_host", "hs_rr01_guest")

	s.tenantExec(t, "hs_rr01_host", hostPassword, "hs_rr01_host",
		`ALTER DATABASE hs_rr01_host SET role = 'hs_rr01_host'`)

	roleSetting := `SELECT count(*)::int FROM pg_catalog.pg_db_role_setting rs
	                  JOIN pg_catalog.pg_database d ON d.oid = rs.setdatabase
	                 WHERE d.datname = 'hs_rr01_host' AND rs.setrole = 0
	                   AND 'role=hs_rr01_host' = ANY (rs.setconfig)`
	require.Equal(t, 1, s.adminQueryInt(t, roleSetting), "positive control: the role default is set")

	unreset, err := s.admin.adminConnConfig("hs_rr01_host")
	require.NoError(t, err)

	c, err := pgx.ConnectConfig(ctx, unreset)
	require.NoError(t, err)

	var currentUser string

	require.NoError(t, c.QueryRow(ctx, `SELECT current_user::text`).Scan(&currentUser))

	_, dropErr := c.Exec(ctx, `DROP OWNED BY hs_rr01_guest`)
	_ = c.Close(ctx)

	require.Equal(t, "hs_rr01_host", currentUser, "positive control: the pinned admin session runs as the host role")
	requireSQLState(t, dropErr, "42501") // insufficient_privilege: the attack works without SET ROLE NONE

	res, err := New(s.admin).Drop(ctx, "hs_rr01_guest", ownerUID("hs_rr01_guest"))
	require.NoError(t, err)
	require.Equal(t, DropResult{DatabaseDropped: true, RoleDropped: true}, res)
	require.Zero(t, s.dropCount(t, "hs_rr01_guest"), "database and role are gone")

	require.Equal(t, 1, s.adminQueryInt(t, roleSetting), "the host's own setting is unchanged")
	require.Equal(t, 2, s.dropCount(t, "hs_rr01_host"), "the host tenant is untouched")
}
