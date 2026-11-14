package pgprovision

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// ErrRoleOwnsRetainedDatabase means role hs_<t> carries this Tenant's stamp
// but owns database hs_<t>, which is stamped for another Tenant UID and is
// therefore kept. The role cannot be dropped while it owns a database, so
// nothing is dropped; an operator resolves it (reassigning or dropping the
// database by hand). A database whose stamp is missing, nulled or not a
// stamp at all is not this case: it is attributed through its owner role
// (threat model L3) and dropped.
var ErrRoleOwnsRetainedDatabase = errors.New("tenant role owns a database stamped for another tenant")

// DropResult reports what Drop did with database and role hs_<t>. A
// "skipped" object exists but is not attributed to the Tenant: a role (or
// database) stamped with another UID or with none, except that a database
// without a stamp counts as the Tenant's when the role stamped for it owns
// it (DatabaseAttributedByRole). A skipped object is left untouched and is
// not an error. All false means neither object existed.
type DropResult struct {
	DatabaseDropped         bool
	RoleDropped             bool
	DatabaseSkippedNotOwned bool
	RoleSkippedNotOwned     bool
	// DatabaseAttributedByRole means the database carried no stamp for
	// this Tenant (missing, nulled by its owner, or not a stamp) and was
	// dropped because its owner is the role stamped for this Tenant. The
	// role stamp cannot be forged by the tenant (NOCREATEROLE); the
	// database comment can, by its owner, so this is a tamper indicator.
	DatabaseAttributedByRole bool
}

// Session termination. pg_terminate_backend is evaluated only for the rows
// the inner WHERE selects; the admin's own backend is never selected.
const (
	terminateDatabaseSessionsSQL = `SELECT count(*)::int FROM (
	    SELECT pg_catalog.pg_terminate_backend(pid) AS terminated
	      FROM pg_catalog.pg_stat_activity
	     WHERE datname = $1 AND pid <> pg_catalog.pg_backend_pid()) s
	 WHERE s.terminated`
	terminateRoleSessionsSQL = `SELECT count(*)::int FROM (
	    SELECT pg_catalog.pg_terminate_backend(pid) AS terminated
	      FROM pg_catalog.pg_stat_activity
	     WHERE usename = $1 AND pid <> pg_catalog.pg_backend_pid()) s
	 WHERE s.terminated`
)

// roleDependentDatabasesSQL lists, sorted, every database other than the
// current one in which role $1 still owns objects or holds privileges
// (pg_shdepend rows with a non-zero dbid; shared objects such as database
// grants have dbid 0 and are handled by DROP OWNED in any database).
// Databases that refuse connections (template0) are left out: DROP OWNED
// cannot run there, and DROP ROLE then reports the dependency.
const roleDependentDatabasesSQL = `SELECT COALESCE(pg_catalog.array_agg(DISTINCT d.datname::text ORDER BY d.datname::text), '{}'::text[])
	  FROM pg_catalog.pg_shdepend s
	  JOIN pg_catalog.pg_database d ON d.oid = s.dbid
	 WHERE s.refclassid = 'pg_catalog.pg_authid'::pg_catalog.regclass
	   AND s.refobjid = (SELECT r.oid FROM pg_catalog.pg_roles r WHERE r.rolname = $1)
	   AND d.datname <> pg_catalog.current_database()
	   AND d.datallowconn`

// dropPlan is the decision Drop makes, before anything is modified.
type dropPlan struct {
	dropDatabase bool
	dropRole     bool
	result       DropResult
}

// planDrop decides which of database and role name are this Tenant's.
//
//   - The role is the Tenant's only when its stamp is OwnerComment(ownerUID).
//     The tenant cannot forge it (the role is NOCREATEROLE).
//   - The database is the Tenant's when its stamp is OwnerComment(ownerUID),
//     or when it carries no stamp for any Tenant (missing, nulled, or text
//     that is not a stamp) and is owned by the role stamped for this Tenant.
//     The database's owner can rewrite its comment, so the comment alone
//     cannot be trusted to keep it out of the purge (threat model L3).
//   - A database stamped for another UID is foreign and is never dropped;
//     if the role stamped for this Tenant owns it, the role cannot be
//     dropped either, so Drop refuses with ErrRoleOwnsRetainedDatabase.
//
// Unlike checkOwnership (Ensure), a database owned by a role that is not
// stamped for this Tenant is never attributed to it.
func planDrop(role roleInfo, db databaseInfo, name, ownerUID string) (dropPlan, error) {
	want := OwnerComment(ownerUID)
	roleOurs := role.exists && role.comment == want

	var plan dropPlan

	if role.exists {
		plan.dropRole = roleOurs
		plan.result.RoleSkippedNotOwned = !roleOurs
	}

	if db.exists {
		foreign := db.comment != want && strings.HasPrefix(db.comment, OwnerCommentPrefix)
		ownedByOurRole := roleOurs && db.owner == name

		switch {
		case db.comment == want:
			plan.dropDatabase = true
		case !foreign && ownedByOurRole:
			plan.dropDatabase = true
			plan.result.DatabaseAttributedByRole = true
		default:
			plan.result.DatabaseSkippedNotOwned = true
		}
	}

	if plan.dropRole && plan.result.DatabaseSkippedNotOwned && db.owner == name {
		return dropPlan{}, fmt.Errorf("%w: role %s owns database %s, which is stamped for another tenant, not %s",
			ErrRoleOwnsRetainedDatabase, name, name, want)
	}

	return plan, nil
}

// Drop tears down the tenant's database and role name: it terminates the
// sessions on the database and drops it, then disables the role's login,
// terminates its sessions, revokes what it owns or was granted in every
// database that still depends on it (DROP OWNED, run in each such database
// and in the admin's maintenance database, which never removes databases)
// and drops it.
//
// Only objects attributed to ownerUID by planDrop are touched. Anything
// else is reported as skipped, not an error, and survives; an absent
// object is a no-op, so Drop is idempotent. A role stamped for this Tenant
// that owns a database stamped for another returns
// ErrRoleOwnsRetainedDatabase and nothing is dropped.
//
// DROP DATABASE cannot run in a transaction, so Drop holds the provisioning
// advisory lock at session level: taken once, before the ownership lookup,
// with the bounded wait of Ensure (ErrCapacityLockBusy when it expires;
// nothing is dropped), and released before returning. Every error on an
// owned object is returned; the result then reports what was done before
// it.
func (p *Provisioner) Drop(ctx context.Context, name, ownerUID string) (DropResult, error) {
	if err := ValidateIdentifier(name); err != nil {
		return DropResult{}, err
	}

	if err := ValidateOwnerUID(ownerUID); err != nil {
		return DropResult{}, err
	}

	scrub := func(op string, err error) error {
		return scrubbed(op, err, string(p.admin.Password))
	}

	cfg, err := p.admin.adminConnConfig(p.admin.DBName)
	if err != nil {
		return DropResult{}, scrub("build admin connection", err)
	}

	c, err := p.dial(ctx, cfg)
	if err != nil {
		return DropResult{}, scrub("connect to postgres "+p.admin.Address()+" as admin", err)
	}

	defer func() {
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeTimeout)
		defer cancel()

		_ = c.Close(closeCtx) // the connection is discarded either way
	}()

	release, err := acquireSessionProvisioningLock(ctx, c, p.lockWait)
	if err != nil {
		return DropResult{}, scrub("drop "+name, err)
	}
	defer release()

	db, err := lookupDatabase(ctx, c, name)
	if err != nil {
		return DropResult{}, scrub("drop "+name, err)
	}

	role, err := lookupRole(ctx, c, name)
	if err != nil {
		return DropResult{}, scrub("drop "+name, err)
	}

	plan, err := planDrop(role, db, name, ownerUID)
	if err != nil {
		return DropResult{DatabaseSkippedNotOwned: db.exists}, err
	}

	result := plan.result
	ident := pgx.Identifier{name}.Sanitize()

	if plan.dropDatabase {
		if err := dropDatabase(ctx, c, name, ident); err != nil {
			return result, scrub("drop database "+name, err)
		}

		result.DatabaseDropped = true
	}

	if plan.dropRole {
		if err := p.dropRole(ctx, c, name, ident); err != nil {
			return result, scrub("drop role "+name, err)
		}

		result.RoleDropped = true
	}

	return result, nil
}

// dropDatabase terminates the sessions on database name and drops it. WITH
// (FORCE) also terminates a session that connected after the explicit
// termination, so a reconnecting client cannot fail the drop.
func dropDatabase(ctx context.Context, c conn, name, ident string) error {
	if err := terminateSessions(ctx, c, terminateDatabaseSessionsSQL, name); err != nil {
		return err
	}

	if _, err := c.Exec(ctx, "DROP DATABASE IF EXISTS "+ident+" WITH (FORCE)"); err != nil {
		return fmt.Errorf("drop database: %w", err)
	}

	return nil
}

// dropRole disables the role's login, terminates its remaining sessions,
// revokes what it owns or was granted and drops it.
//
// DROP OWNED acts on the current database and on shared objects only. A
// grant to the role inside another database (another tenant's owner role
// running GRANT SELECT ... TO hs_<t> in its own database, threat model L4)
// would otherwise make DROP ROLE fail with 2BP01 on every retry, so every
// database holding such a dependency is visited first, over its own admin
// connection. NOLOGIN comes first so the role cannot open a new session
// between the termination and the drop.
func (p *Provisioner) dropRole(ctx context.Context, c conn, name, ident string) error {
	if _, err := c.Exec(ctx, "ALTER ROLE "+ident+" NOLOGIN"); err != nil {
		return fmt.Errorf("disable role login: %w", err)
	}

	if err := terminateSessions(ctx, c, terminateRoleSessionsSQL, name); err != nil {
		return err
	}

	var databases []string

	if err := c.QueryRow(ctx, roleDependentDatabasesSQL, name).Scan(&databases); err != nil {
		return fmt.Errorf("list databases depending on role: %w", err)
	}

	for _, database := range databases {
		if err := p.dropOwnedIn(ctx, database, ident); err != nil {
			return err
		}
	}

	if _, err := c.Exec(ctx, "DROP OWNED BY "+ident); err != nil {
		return fmt.Errorf("revoke role privileges: %w", err)
	}

	if _, err := c.Exec(ctx, "DROP ROLE IF EXISTS "+ident); err != nil {
		return fmt.Errorf("drop role: %w", err)
	}

	return nil
}

// dropOwnedIn runs DROP OWNED BY ident in database, connected as the admin
// with the provisioner's admin settings. database comes from pg_database
// and is set on the parsed configuration, never formatted into a
// connection string.
func (p *Provisioner) dropOwnedIn(ctx context.Context, database, ident string) error {
	cfg, err := p.admin.adminConnConfig(p.admin.DBName)
	if err != nil {
		return fmt.Errorf("build admin connection: %w", err)
	}

	cfg.Database = database

	dc, err := p.dial(ctx, cfg)
	if err != nil {
		return fmt.Errorf("connect to database %q as admin: %w", database, err)
	}

	defer func() {
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeTimeout)
		defer cancel()

		_ = dc.Close(closeCtx) // the connection is discarded either way
	}()

	if _, err := dc.Exec(ctx, "DROP OWNED BY "+ident); err != nil {
		return fmt.Errorf("revoke role privileges in database %q: %w", database, err)
	}

	return nil
}

func terminateSessions(ctx context.Context, c conn, sql, name string) error {
	var terminated int

	if err := c.QueryRow(ctx, sql, name).Scan(&terminated); err != nil {
		return fmt.Errorf("terminate sessions: %w", err)
	}

	return nil
}
