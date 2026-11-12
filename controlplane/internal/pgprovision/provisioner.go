package pgprovision

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// roleAttributes are asserted on every tenant role: it may log in and
// nothing else (spec: no superuser, create-database or create-role).
const roleAttributes = "LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS"

// PostgreSQL SQLSTATE codes handled explicitly.
const (
	sqlStateDuplicateObject   = "42710" // CREATE ROLE raced with another creator
	sqlStateDuplicateDatabase = "42P04" // CREATE DATABASE raced with another creator
)

// closeTimeout bounds the graceful close of the admin connection.
const closeTimeout = 5 * time.Second

// conn is the subset of *pgx.Conn the provisioner uses.
type conn interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Close(ctx context.Context) error
}

// dialFunc opens a connection.
type dialFunc func(ctx context.Context, cfg *pgx.ConnConfig) (conn, error)

func dialPgx(ctx context.Context, cfg *pgx.ConnConfig) (conn, error) {
	c, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, err // wrapped and scrubbed by the caller
	}

	return c, nil
}

// queryExecModeSimple makes pgx quote arguments client side, for DDL that
// cannot take bind parameters.
const queryExecModeSimple = pgx.QueryExecModeSimpleProtocol

// maintenanceDatabase is the default maintenance database. Its PUBLIC
// CONNECT/TEMPORARY grants are revoked only when the admin Secret's dbname
// is this one (M2); with any other dbname the revocation is skipped and the
// controller logs that at V(1).
const maintenanceDatabase = DefaultDBName

// Provisioner ensures tenant roles and databases on one server. It opens a
// connection per Ensure call and holds no state between calls, so a
// Provisioner may be built per reconcile from the current admin Secret.
type Provisioner struct {
	admin           AdminConfig
	dial            dialFunc
	connectionLimit int
}

// Option configures a Provisioner.
type Option func(*Provisioner)

// WithConnectionLimit sets the CONNECTION LIMIT asserted on tenant roles;
// values below MinConnectionLimit are refused by Ensure.
func WithConnectionLimit(limit int) Option {
	return func(p *Provisioner) { p.connectionLimit = limit }
}

// New returns a Provisioner for the server described by admin. The tenant
// connection limit defaults to DefaultConnectionLimit.
func New(admin AdminConfig, opts ...Option) *Provisioner {
	p := &Provisioner{admin: admin, dial: dialPgx, connectionLimit: DefaultConnectionLimit}
	for _, opt := range opts {
		opt(p)
	}

	return p
}

// Ensure makes role and database name exist, with the role owning the
// database, holding only LOGIN with a bounded CONNECTION LIMIT,
// authenticating with password, and being the only non-admin role allowed
// to connect. The database is created from template0 and stamped with
// ownerUID (the Tenant UID).
//
// Order matters (security review 6.4, M4): an existing database stamped
// with another UID is refused with ErrForeignDatabase before the role is
// touched, so a reused tenant name cannot reset the previous owner's role
// password. A role that does not exist yet is created only if the server's
// connection budget has room for it (ErrCapacity).
//
// It is idempotent: on an existing role it re-asserts the attributes, the
// connection limit and the password; on an existing database it re-asserts
// ownership and the CONNECT restriction.
//
// name, password, ownerUID and the connection limit are validated before
// any connection is made.
func (p *Provisioner) Ensure(ctx context.Context, name, password, ownerUID string) error {
	if err := p.validate(name, password, ownerUID); err != nil {
		return err
	}

	verifier, err := scramVerifier(password)
	if err != nil {
		return err
	}

	// scrub replaces any error that quotes credential material.
	scrub := func(op string, err error) error {
		return scrubbed(op, err, password, verifier, string(p.admin.Password))
	}

	cfg, err := p.admin.adminConnConfig(p.admin.DBName)
	if err != nil {
		return scrub("build admin connection", err)
	}

	c, err := p.dial(ctx, cfg)
	if err != nil {
		return scrub("connect to postgres "+p.admin.Address()+" as admin", err)
	}

	defer func() {
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeTimeout)
		defer cancel()

		_ = c.Close(closeCtx) // the connection is discarded either way
	}()

	ident := pgx.Identifier{name}.Sanitize()

	db, err := lookupDatabase(ctx, c, name)
	if err != nil {
		return scrub("ensure database "+name, err)
	}

	if err := checkOwner(db, name, ownerUID); err != nil {
		return err
	}

	if err := ensureRole(ctx, c, name, ident, verifier, p.connectionLimit); err != nil {
		return scrub("ensure role "+name, err)
	}

	if err := ensureDatabase(ctx, c, db, name, ident, ownerUID); err != nil {
		return scrub("ensure database "+name, err)
	}

	if err := restrictConnect(ctx, c, ident, p.admin.DBName == maintenanceDatabase); err != nil {
		return scrub("restrict connect on database "+name, err)
	}

	return nil
}

func (p *Provisioner) validate(name, password, ownerUID string) error {
	if err := ValidateIdentifier(name); err != nil {
		return err
	}

	if err := ValidatePassword(password); err != nil {
		return err
	}

	if err := ValidateOwnerUID(ownerUID); err != nil {
		return err
	}

	return ValidateConnectionLimit(p.connectionLimit)
}

// roleInfo is what the provisioner needs to know about a tenant role.
type roleInfo struct {
	exists         bool
	extraPrivilege bool
	connLimit      int
}

func lookupRole(ctx context.Context, c conn, name string) (roleInfo, error) {
	var info roleInfo

	err := c.QueryRow(ctx,
		`SELECT (rolsuper OR rolcreatedb OR rolcreaterole OR rolreplication OR rolbypassrls OR NOT rolcanlogin),
		        rolconnlimit
		   FROM pg_catalog.pg_roles WHERE rolname = $1`,
		name,
	).Scan(&info.extraPrivilege, &info.connLimit)

	switch {
	case isNoRows(err):
		return roleInfo{}, nil
	case err != nil:
		return roleInfo{}, fmt.Errorf("look up role: %w", err)
	}

	info.exists = true

	return info, nil
}

// ensureRole creates the role or re-asserts its attributes, connection
// limit and password. The verifier is passed as a parameter in
// simple-protocol mode, so pgx quotes it as a literal client side; DDL
// cannot take bind parameters. limit is a validated integer formatted with
// %d, never user text.
func ensureRole(ctx context.Context, c conn, name, ident, verifier string, limit int) error {
	role, err := lookupRole(ctx, c, name)
	if err != nil {
		return err
	}

	if !role.exists {
		if err := checkCapacity(ctx, c, limit); err != nil {
			return err
		}

		_, err := c.Exec(ctx, fmt.Sprintf("CREATE ROLE %s WITH %s CONNECTION LIMIT %d PASSWORD $1", ident, roleAttributes, limit),
			queryExecModeSimple, verifier)
		if err == nil {
			return nil
		}

		if !hasSQLState(err, sqlStateDuplicateObject) {
			return fmt.Errorf("create role: %w", err)
		}
		// Created concurrently: fall through and assert everything.
		role = roleInfo{exists: true, extraPrivilege: true, connLimit: -1}
	}

	if role.extraPrivilege {
		if _, err := c.Exec(ctx, "ALTER ROLE "+ident+" WITH "+roleAttributes); err != nil {
			return fmt.Errorf("reset role attributes: %w", err)
		}
	}

	if role.connLimit != limit {
		if _, err := c.Exec(ctx, fmt.Sprintf("ALTER ROLE %s WITH CONNECTION LIMIT %d", ident, limit)); err != nil {
			return fmt.Errorf("reset role connection limit: %w", err)
		}
	}

	if _, err := c.Exec(ctx, "ALTER ROLE "+ident+" WITH PASSWORD $1", queryExecModeSimple, verifier); err != nil {
		return fmt.Errorf("set role password: %w", err)
	}

	return nil
}

// ensureDatabase creates the database from template0 (never template1,
// which a non-superuser could have planted objects in on PostgreSQL 14 and
// older; security review 6.4, M2), owned by the role and stamped with
// ownerUID, or re-asserts the owner of an existing database already
// accepted by checkOwner. CREATE DATABASE has no IF NOT EXISTS, so the
// catalog was checked first and a concurrent duplicate is re-checked.
func ensureDatabase(ctx context.Context, c conn, db databaseInfo, name, ident, ownerUID string) error {
	if !db.exists {
		_, err := c.Exec(ctx, "CREATE DATABASE "+ident+" OWNER "+ident+" TEMPLATE template0")
		if err == nil {
			return stampOwner(ctx, c, ident, ownerUID)
		}

		if !hasSQLState(err, sqlStateDuplicateDatabase) {
			return fmt.Errorf("create database: %w", err)
		}

		// Created concurrently: whoever won must have stamped the same UID.
		if db, err = lookupDatabase(ctx, c, name); err != nil {
			return err
		}

		if err := checkOwner(db, name, ownerUID); err != nil {
			return err
		}
	}

	if db.owner == name {
		return nil
	}

	if _, err := c.Exec(ctx, "ALTER DATABASE "+ident+" OWNER TO "+ident); err != nil {
		return fmt.Errorf("set database owner: %w", err)
	}

	return nil
}

// restrictConnect removes PUBLIC's default CONNECT and TEMPORARY privileges
// so no other tenant role can open the database, then grants CONNECT to the
// owning role explicitly. Superusers bypass privilege checks, so the admin
// role can still connect.
//
// With revokeMaintenance it also revokes PUBLIC's CONNECT and TEMPORARY on
// the maintenance database postgres and CONNECT on template1 (M2), so a
// tenant role can open no database but its own. Shared catalogs (role and
// database names) stay readable from inside the tenant's own database;
// that residual visibility is documented, not prevented.
//
// Every statement is idempotent.
func restrictConnect(ctx context.Context, c conn, ident string, revokeMaintenance bool) error {
	statements := []string{
		"REVOKE CONNECT, TEMPORARY ON DATABASE " + ident + " FROM PUBLIC",
		"GRANT CONNECT ON DATABASE " + ident + " TO " + ident,
	}

	if revokeMaintenance {
		statements = append(statements,
			"REVOKE CONNECT, TEMPORARY ON DATABASE postgres FROM PUBLIC",
			"REVOKE CONNECT ON DATABASE template1 FROM PUBLIC",
		)
	}

	for _, stmt := range statements {
		if _, err := c.Exec(ctx, stmt); err != nil {
			return fmt.Errorf("%s: %w", stmt, err)
		}
	}

	return nil
}

func isNoRows(err error) bool {
	return errors.Is(err, pgx.ErrNoRows)
}

func hasSQLState(err error, code string) bool {
	var pgErr *pgconn.PgError

	return errors.As(err, &pgErr) && pgErr.Code == code
}

// errCredentialInError replaces an error whose text contained credential
// material.
var errCredentialInError = errors.New("error text withheld because it contained credential material")

// scrubbed wraps err with op unless its text contains any of secrets, in
// which case the original error is dropped entirely (its chain could be
// formatted later) and only its SQLSTATE, if any, is kept.
func scrubbed(op string, err error, secrets ...string) error {
	msg := err.Error()

	for _, s := range secrets {
		if s != "" && strings.Contains(msg, s) {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) {
				return fmt.Errorf("%s: SQLSTATE %s: %w", op, pgErr.Code, errCredentialInError)
			}

			return fmt.Errorf("%s: %w", op, errCredentialInError)
		}
	}

	return fmt.Errorf("%s: %w", op, err)
}
