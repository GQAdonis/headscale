package pgprovision

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/go-logr/logr"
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
	sqlStateLockNotAvailable  = "55P03" // lock_timeout expired waiting for a lock
)

// capacityLockName names the server-wide provisioning advisory lock. It
// serializes, across every provisioner (operator replicas included), the
// capacity check with role creation, and the CONNECT restriction of tenant
// and maintenance databases (D-01). pg_advisory_xact_lock takes the bigint key
// hashtext(capacityLockName): a fixed value, the same on every server
// and operator version, held until the creating transaction ends.
const capacityLockName = "tenancy.know-me.tools/capacity"

// capacityLockSQL acquires the provisioning lock for the current
// transaction. Callers go through acquireProvisioningLock, which first
// bounds the wait with SET LOCAL lock_timeout (W-13).
const capacityLockSQL = "SELECT pg_catalog.pg_advisory_xact_lock(pg_catalog.hashtext('" + capacityLockName + "'))"

// sessionLockSQL and sessionUnlockSQL take and release the same lock at
// session level (Drop: DROP DATABASE cannot run in a transaction). A
// session-level and a transaction-level lock on one key conflict, so Drop
// and Ensure still exclude each other. Callers go through
// acquireSessionProvisioningLock.
const (
	sessionLockSQL   = "SELECT pg_catalog.pg_advisory_lock(pg_catalog.hashtext('" + capacityLockName + "'))"
	sessionUnlockSQL = "SELECT pg_catalog.pg_advisory_unlock(pg_catalog.hashtext('" + capacityLockName + "'))"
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
	// lockWait bounds the provisioning-lock wait when the reconcile
	// context has no deadline (and caps it when it has one).
	lockWait time.Duration
}

// Option configures a Provisioner.
type Option func(*Provisioner)

// WithConnectionLimit sets the CONNECTION LIMIT asserted on tenant roles;
// values below MinConnectionLimit are refused by Ensure.
func WithConnectionLimit(limit int) Option {
	return func(p *Provisioner) { p.connectionLimit = limit }
}

// WithLockWait sets the bound on the provisioning-lock wait used when the
// reconcile context has no deadline; zero or less means DefaultLockWait.
func WithLockWait(d time.Duration) Option {
	return func(p *Provisioner) { p.lockWait = d }
}

// New returns a Provisioner for the server described by admin. The tenant
// connection limit defaults to DefaultConnectionLimit and the lock wait to
// DefaultLockWait.
func New(admin AdminConfig, opts ...Option) *Provisioner {
	p := &Provisioner{admin: admin, dial: dialPgx, connectionLimit: DefaultConnectionLimit, lockWait: DefaultLockWait}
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
// Order matters (security review 6.4, M4; re-review 6.6, NM1): the role
// and database are looked up and attributed to ownerUID (checkOwnership)
// before anything is modified, so a reused tenant name cannot reset the
// previous owner's role password; refusals are ErrForeignDatabase. A new
// role is created and stamped with ownerUID in one transaction, and only
// if the server's connection budget has room for it (ErrCapacity). The
// database is created and then stamped; if that is interrupted, the next
// Ensure accepts the unstamped database because its owner role carries
// ownerUID, and stamps it.
//
// It is idempotent: on an existing role it re-asserts the attributes, the
// connection limit and the password; on an existing database it re-asserts
// ownership and the CONNECT restriction, revoking CONNECT from any role
// other than the owner and the admin role (W-15).
//
// Every wait for the provisioning lock is bounded by ctx's deadline, or by
// the lock-wait default without one; hitting the bound returns
// ErrCapacityLockBusy (W-13).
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

	role, err := lookupRole(ctx, c, name)
	if err != nil {
		return scrub("ensure role "+name, err)
	}

	if err := checkOwnership(role, db, name, ownerUID); err != nil {
		return err
	}

	spec := roleSpec{
		name:     name,
		ident:    ident,
		verifier: verifier,
		limit:    p.connectionLimit,
		ownerUID: ownerUID,
		lockWait: p.lockWait,
	}
	if err := ensureRole(ctx, c, role, spec); err != nil {
		return scrub("ensure role "+name, err)
	}

	if err := ensureDatabase(ctx, c, db, name, ident, ownerUID); err != nil {
		return scrub("ensure database "+name, err)
	}

	restriction := connectRestriction{
		name:              name,
		ident:             ident,
		admin:             p.admin.User,
		revokeMaintenance: p.admin.DBName == maintenanceDatabase,
		lockWait:          p.lockWait,
	}
	if err := restrictConnect(ctx, c, restriction); err != nil {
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
	comment        string
}

func lookupRole(ctx context.Context, c conn, name string) (roleInfo, error) {
	var info roleInfo

	err := c.QueryRow(ctx,
		`SELECT (rolsuper OR rolcreatedb OR rolcreaterole OR rolreplication OR rolbypassrls OR NOT rolcanlogin),
		        rolconnlimit,
		        COALESCE(pg_catalog.shobj_description(oid, 'pg_authid'), '')
		   FROM pg_catalog.pg_roles WHERE rolname = $1`,
		name,
	).Scan(&info.extraPrivilege, &info.connLimit, &info.comment)

	switch {
	case isNoRows(err):
		return roleInfo{}, nil
	case err != nil:
		return roleInfo{}, fmt.Errorf("look up role: %w", err)
	}

	info.exists = true

	return info, nil
}

// roleSpec is the desired state of a tenant role.
type roleSpec struct {
	name     string
	ident    string // name, quoted as an identifier
	verifier string // SCRAM verifier, never the password
	limit    int
	ownerUID string
	lockWait time.Duration
}

// ensureRole creates the role (stamped with the owner UID in the same
// transaction) or re-asserts its stamp, attributes, connection limit and
// password. role is the lookup checkOwnership accepted. The verifier is
// passed as a parameter in simple-protocol mode, so pgx quotes it as a
// literal client side; DDL cannot take bind parameters. limit is a
// validated integer formatted with %d, never user text.
func ensureRole(ctx context.Context, c conn, role roleInfo, spec roleSpec) error {
	if !role.exists {
		created, err := createStampedRole(ctx, c, spec)
		if err != nil || created {
			return err
		}

		// Created concurrently: only a creator stamping the same UID wins.
		if role, err = lookupRole(ctx, c, spec.name); err != nil {
			return err
		}

		if role.comment != OwnerComment(spec.ownerUID) {
			return fmt.Errorf("%w: role %s was created concurrently without stamp %s",
				ErrForeignDatabase, spec.name, OwnerComment(spec.ownerUID))
		}
	}

	// An unstamped role is accepted only next to a database stamped with
	// this UID (checkOwnership); bind it to the Tenant now.
	if role.comment == "" {
		if err := stampRole(ctx, c, spec.ident, spec.ownerUID); err != nil {
			return err
		}
	}

	if role.extraPrivilege {
		if _, err := c.Exec(ctx, "ALTER ROLE "+spec.ident+" WITH "+roleAttributes); err != nil {
			return fmt.Errorf("reset role attributes: %w", err)
		}
	}

	if role.connLimit != spec.limit {
		if _, err := c.Exec(ctx, fmt.Sprintf("ALTER ROLE %s WITH CONNECTION LIMIT %d", spec.ident, spec.limit)); err != nil {
			return fmt.Errorf("reset role connection limit: %w", err)
		}
	}

	if _, err := c.Exec(ctx, "ALTER ROLE "+spec.ident+" WITH PASSWORD $1", queryExecModeSimple, spec.verifier); err != nil {
		return fmt.Errorf("set role password: %w", err)
	}

	return nil
}

// createStampedRole creates the role in one transaction that, in order:
// bounds the lock wait (SET LOCAL lock_timeout), takes the server-wide
// provisioning advisory lock, re-checks that the role still does not
// exist, re-counts tenant roles against the connection budget
// (ErrCapacity), runs CREATE ROLE and COMMENT ON ROLE, and commits. The
// lock serializes count-then-create across operator replicas, so two
// concurrent creators cannot both pass the check and jointly exceed the
// budget (final review, pgprovision). A role never exists without its owner
// stamp (NM1). It reports created=false, err=nil when another creator won
// the race; the transaction is then rolled back. A lock wait that hits its
// bound returns ErrCapacityLockBusy, a transient error.
func createStampedRole(ctx context.Context, c conn, spec roleSpec) (created bool, err error) {
	created, err = lockedTx(ctx, c, spec.lockWait, func() (bool, error) {
		// Under the lock: a creator that held it before us may have
		// created this very role; it is then counted below and must not be
		// refused as over capacity. The caller re-checks its stamp.
		role, err := lookupRole(ctx, c, spec.name)
		if err != nil {
			return false, err
		}

		if role.exists {
			return false, nil
		}

		if err := checkCapacity(ctx, c, spec.limit); err != nil {
			return false, err
		}

		_, err = c.Exec(ctx,
			fmt.Sprintf("CREATE ROLE %s WITH %s CONNECTION LIMIT %d PASSWORD $1", spec.ident, roleAttributes, spec.limit),
			queryExecModeSimple, spec.verifier)

		switch {
		case hasSQLState(err, sqlStateDuplicateObject):
			return false, nil
		case err != nil:
			return false, fmt.Errorf("create role: %w", err)
		}

		if err := stampRole(ctx, c, spec.ident, spec.ownerUID); err != nil {
			return false, err
		}

		return true, nil
	})
	if err != nil {
		return false, fmt.Errorf("create role transaction: %w", err)
	}

	return created, nil
}

// ensureDatabase creates the database from template0 (never template1,
// which a non-superuser could have planted objects in on PostgreSQL 14 and
// older; security review 6.4, M2), owned by the role, and stamps it with
// ownerUID; or, for an existing database accepted by checkOwnership, stamps
// it if the stamp was lost (NM1) and re-asserts the owner. CREATE DATABASE
// has no IF NOT EXISTS and cannot run in a transaction, so the catalog was
// checked first and a concurrent duplicate is re-checked. It never changes
// datallowconn (ALLOW_CONNECTIONS).
func ensureDatabase(ctx context.Context, c conn, db databaseInfo, name, ident, ownerUID string) error {
	if !db.exists {
		_, err := c.Exec(ctx, "CREATE DATABASE "+ident+" OWNER "+ident+" TEMPLATE template0")
		if err == nil {
			return stampOwner(ctx, c, ident, ownerUID)
		}

		if !hasSQLState(err, sqlStateDuplicateDatabase) {
			return fmt.Errorf("create database: %w", err)
		}

		// Created concurrently: it must be attributable to this Tenant. The
		// role is this Tenant's by now (ensureRole ran).
		if db, err = lookupDatabase(ctx, c, name); err != nil {
			return err
		}

		ours := roleInfo{exists: true, comment: OwnerComment(ownerUID)}
		if err := checkOwnership(ours, db, name, ownerUID); err != nil {
			return err
		}
	}

	if db.comment == "" {
		if err := stampOwner(ctx, c, ident, ownerUID); err != nil {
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

// connectRestriction describes who may connect to one tenant database.
type connectRestriction struct {
	name  string // database and owning role name
	ident string // name, quoted as an identifier
	// admin is the admin role; it keeps any explicit grant it holds.
	admin string
	// revokeMaintenance also revokes PUBLIC's access to the maintenance
	// databases (M2).
	revokeMaintenance bool
	lockWait          time.Duration
}

// restrictConnect runs restrictConnectOnce in a transaction that holds the
// provisioning advisory lock, so concurrent provisioners never update the
// same pg_database ACL at once (D-01). A concurrent-update failure
// (SQLSTATE XX000, "tuple concurrently updated", still possible from
// writers outside the operator) rolls back and is retried up to
// maxRestrictAttempts times with a log entry per retry; when the attempts
// run out the last error is returned. It never reports success for a
// restriction that was not committed.
func restrictConnect(ctx context.Context, c conn, r connectRestriction) error {
	log := logr.FromContextOrDiscard(ctx)

	var err error

	for attempt := 1; attempt <= maxRestrictAttempts; attempt++ {
		_, err = lockedTx(ctx, c, r.lockWait, func() (bool, error) {
			return true, restrictConnectOnce(ctx, c, r)
		})
		if !hasSQLState(err, sqlStateInternalError) {
			return err
		}

		if attempt == maxRestrictAttempts {
			break
		}

		log.Info("retrying database CONNECT restriction after a concurrent catalog update",
			"database", r.name, "attempt", attempt, "maxAttempts", maxRestrictAttempts, "sqlstate", sqlStateInternalError)

		if waitErr := sleepCtx(ctx, restrictRetryBackoff*time.Duration(attempt)); waitErr != nil {
			return fmt.Errorf("retry connect restriction: %w (last error: %w)", waitErr, err)
		}
	}

	return fmt.Errorf("connect restriction still failing after %d attempts: %w", maxRestrictAttempts, err)
}

// restrictConnectOnce removes PUBLIC's default CONNECT and TEMPORARY
// privileges so no other tenant role can open the database, grants CONNECT
// to the owning role explicitly, and revokes CONNECT and TEMPORARY from
// every other role holding an explicit grant except the admin role (W-15):
// a grant such as GRANT CONNECT ON DATABASE hs_bravo TO hs_alpha, made out
// of band, is removed on the next reconcile. Superusers bypass privilege
// checks, so the admin role can still connect.
//
// The admin role is assumed to be a superuser (documented in
// deploy/base/README.md); a superuser's REVOKE acts as the database owner,
// which is the grantor of every grant made by a superuser or the owner.
//
// With revokeMaintenance it also revokes PUBLIC's CONNECT and TEMPORARY on
// the maintenance database postgres and CONNECT on template1 (M2), so a
// tenant role can open no database but its own. Shared catalogs (role and
// database names) stay readable from inside the tenant's own database;
// that residual visibility is documented, not prevented.
//
// Every statement is idempotent.
func restrictConnectOnce(ctx context.Context, c conn, r connectRestriction) error {
	statements := []string{
		"REVOKE CONNECT, TEMPORARY ON DATABASE " + r.ident + " FROM PUBLIC",
		"GRANT CONNECT ON DATABASE " + r.ident + " TO " + r.ident,
	}

	if err := execAll(ctx, c, statements); err != nil {
		return err
	}

	grantees, err := connectGrantees(ctx, c, r.name)
	if err != nil {
		return err
	}

	revokes := []string{}

	for _, grantee := range grantees {
		if grantee == r.name || grantee == r.admin {
			continue
		}

		revokes = append(revokes,
			"REVOKE CONNECT, TEMPORARY ON DATABASE "+r.ident+" FROM "+pgx.Identifier{grantee}.Sanitize())
	}

	if r.revokeMaintenance {
		revokes = append(revokes,
			"REVOKE CONNECT, TEMPORARY ON DATABASE postgres FROM PUBLIC",
			"REVOKE CONNECT ON DATABASE template1 FROM PUBLIC",
		)
	}

	return execAll(ctx, c, revokes)
}

// connectGranteesSQL lists the roles holding an explicit CONNECT or
// TEMPORARY grant on database $1. PUBLIC (grantee 0) has no pg_roles row
// and is therefore never listed.
const connectGranteesSQL = `SELECT COALESCE(array_agg(DISTINCT r.rolname::text ORDER BY r.rolname::text), ARRAY[]::text[])
	  FROM pg_catalog.pg_database d
	  CROSS JOIN LATERAL pg_catalog.aclexplode(d.datacl) AS a
	  JOIN pg_catalog.pg_roles r ON r.oid = a.grantee
	 WHERE d.datname = $1
	   AND a.privilege_type IN ('CONNECT', 'TEMPORARY')`

func connectGrantees(ctx context.Context, c conn, name string) ([]string, error) {
	grantees := []string{}

	if err := c.QueryRow(ctx, connectGranteesSQL, name).Scan(&grantees); err != nil {
		return nil, fmt.Errorf("read connect grants: %w", err)
	}

	return grantees, nil
}

func execAll(ctx context.Context, c conn, statements []string) error {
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
