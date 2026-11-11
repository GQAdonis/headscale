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
		Cmd: []string{"postgres", "-c", "log_statement=all"},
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

// Spec "Per-tenant role and database": first reconcile, repeated reconcile
// and operator restart (a fresh Provisioner) all succeed, create exactly
// one role and one database, keep the role as owner with no extra
// privilege, and the stored password still authenticates.
func TestIntegrationEnsureIsIdempotent(t *testing.T) {
	s := requirePostgres(t)
	ctx := context.Background()
	password := GeneratePassword()

	require.NoError(t, New(s.admin).Ensure(ctx, "hs_team_a", password))
	require.NoError(t, New(s.admin).Ensure(ctx, "hs_team_a", password), "repeated reconcile")
	require.NoError(t, New(s.admin).Ensure(ctx, "hs_team_a", password), "operator restart")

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

	require.NoError(t, New(s.admin).Ensure(ctx, "hs_drift", password))

	cfg, err := s.admin.adminConnConfig("postgres")
	require.NoError(t, err)

	c, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)

	_, err = c.Exec(ctx, `ALTER ROLE hs_drift CREATEDB CREATEROLE`)
	require.NoError(t, err)
	require.NoError(t, c.Close(ctx))

	require.NoError(t, New(s.admin).Ensure(ctx, "hs_drift", password))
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

	require.NoError(t, New(s.admin).Ensure(ctx, "hs_alpha", alphaPassword))
	require.NoError(t, New(s.admin).Ensure(ctx, "hs_bravo", bravoPassword))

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

	require.NoError(t, New(s.admin).Ensure(ctx, "hs_logcheck", password))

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

	err := New(wrongAdmin).Ensure(ctx, "hs_logcheck", password)
	require.Error(t, err)
	require.NotContains(t, err.Error(), password)
	require.NotContains(t, err.Error(), string(wrongAdmin.Password))
}
