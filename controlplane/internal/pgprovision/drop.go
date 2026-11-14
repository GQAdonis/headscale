package pgprovision

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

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
	// this Tenant (missing, nulled by its owner, not a stamp, or another
	// Tenant's stamp) and was dropped because its owner is the role stamped
	// for this Tenant. The role stamp cannot be forged by the tenant
	// (NOCREATEROLE); the database comment can, by its owner, so this is a
	// tamper indicator.
	DatabaseAttributedByRole bool
	// DatabaseStampForged means the database dropped through its owner
	// role (DatabaseAttributedByRole) carried another Tenant's stamp. That
	// state is never legitimate: checkOwnership never lets one Tenant's
	// role own a database stamped for another, so only the role itself,
	// as the database owner, can have written it (security review R-01).
	DatabaseStampForged bool
	// ReopenedDatabases are the databases that refused connections
	// (datallowconn false) and held a dependency of the role: each was
	// opened for connections as the admin to revoke the role's grants
	// there, then set to refuse connections again (security review R-02).
	// Restored reports whether that restore succeeded; a failed restore
	// leaves the database accepting connections and is also returned as an
	// error naming the database (security review RR-03).
	ReopenedDatabases []ReopenedDatabase
}

// ReopenedDatabase is one database Drop opened for connections.
type ReopenedDatabase struct {
	// Name is the database name, from pg_database.
	Name string
	// Restored is true when ALLOW_CONNECTIONS false was set again. When
	// false the database accepts connections until an admin runs
	// ALTER DATABASE ... ALLOW_CONNECTIONS false.
	Restored bool
}

// ErrAdminIdentityChanged reports an admin session whose current_user is
// not its session_user after SET ROLE NONE: the session would not act with
// the admin's privileges, so nothing is run in it (security review RR-01).
var ErrAdminIdentityChanged = errors.New("admin session does not run as the admin role")

// Session identity. A database owner can ALTER DATABASE ... SET role, and
// that default applies to every session opened there, the admin's
// included: a superuser is a member of every role, so it is assumed at
// session start. DROP OWNED then runs with the tenant's privileges and is
// denied, wedging another tenant's purge (security review RR-01). SET ROLE
// NONE restores the session user; the query confirms it took effect.
const (
	resetRoleSQL       = "SET ROLE NONE"
	sessionIdentitySQL = "SELECT current_user = session_user"
)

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

// roleDependentDatabasesSQL lists, sorted by name, every database other
// than the current one in which role $1 still owns objects or holds
// privileges (pg_shdepend rows with a non-zero dbid; shared objects such as
// database grants have dbid 0 and are handled by DROP OWNED in any
// database), with its datallowconn. A database that refuses connections is
// listed too: its owner, another tenant, can set ALLOW_CONNECTIONS false
// after granting to the role, and leaving it out would make DROP ROLE fail
// with 2BP01 on every retry (security review R-02). The two arrays are
// aligned by name.
const roleDependentDatabasesSQL = `SELECT COALESCE(pg_catalog.array_agg(d.datname::text ORDER BY d.datname::text), '{}'::text[]),
	       COALESCE(pg_catalog.array_agg(d.datallowconn ORDER BY d.datname::text), '{}'::boolean[])
	  FROM pg_catalog.pg_database d
	 WHERE d.datname <> pg_catalog.current_database()
	   AND EXISTS (SELECT 1 FROM pg_catalog.pg_shdepend s
	                WHERE s.dbid = d.oid
	                  AND s.refclassid = 'pg_catalog.pg_authid'::pg_catalog.regclass
	                  AND s.refobjid = (SELECT r.oid FROM pg_catalog.pg_roles r WHERE r.rolname = $1))`

// templateDatabase is never opened for connections by Drop: a role cannot
// gain a dependency there without a superuser, and a template that
// accepted connections, even briefly, could be modified.
const templateDatabase = "template0"

// restoreTimeout bounds the ALTER DATABASE ... ALLOW_CONNECTIONS false
// that closes a database Drop opened, run on a context detached from the
// reconcile context so a cancelled reconcile still restores it.
const restoreTimeout = 10 * time.Second

// dependentDatabase is one database holding a dependency of the role.
type dependentDatabase struct {
	name          string
	allowsConnect bool
}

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
//     or, whatever its comment says, when it is owned by the role stamped
//     for this Tenant. The database's owner can rewrite its comment, so the
//     comment alone cannot keep it out of the purge (threat model L3). That
//     includes a comment naming another Tenant (security review R-01):
//     checkOwnership never lets one Tenant's role own a database stamped
//     for another, so such a stamp can only have been written by the role
//     itself; the database is dropped and DatabaseStampForged reported.
//   - Otherwise a database stamped for another UID, or unstamped and owned
//     by anyone else, is not the Tenant's and is never dropped. The role
//     then does not own it, so dropping the role is not blocked.
//
// Unlike checkOwnership (Ensure), a database owned by a role that is not
// stamped for this Tenant is never attributed to it.
func planDrop(role roleInfo, db databaseInfo, name, ownerUID string) dropPlan {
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
		case ownedByOurRole:
			plan.dropDatabase = true
			plan.result.DatabaseAttributedByRole = true
			plan.result.DatabaseStampForged = foreign
		default:
			plan.result.DatabaseSkippedNotOwned = true
		}
	}

	return plan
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
// object is a no-op, so Drop is idempotent.
//
// Every admin session pins default_transaction_read_only=off and
// search_path=pg_catalog as startup parameters (adminConnConfig), so a
// database owner's ALTER DATABASE ... SET cannot make the admin's
// statements fail or resolve unqualified names in a tenant schema
// (security review R-02). Every admin session also runs SET ROLE NONE and
// checks current_user = session_user before anything else, so a role
// default set on a database cannot make the admin act as a tenant
// (assumeSessionIdentity, security review RR-01).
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

	if err := assumeSessionIdentity(ctx, c, p.admin.DBName); err != nil {
		return DropResult{}, scrub("drop "+name, err)
	}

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

	plan := planDrop(role, db, name, ownerUID)
	result := plan.result
	ident := pgx.Identifier{name}.Sanitize()

	if plan.dropDatabase {
		if err := dropDatabase(ctx, c, name, ident); err != nil {
			return result, scrub("drop database "+name, err)
		}

		result.DatabaseDropped = true
	}

	if plan.dropRole {
		reopened, err := p.dropRole(ctx, c, name, ident)
		result.ReopenedDatabases = reopened

		if err != nil {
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
// connection, including one whose owner made it refuse connections
// (dropOwnedInClosed). NOLOGIN comes first so the role cannot open a new
// session between the termination and the drop. reopened lists the
// databases that were temporarily opened for connections, with the outcome
// of closing each again.
func (p *Provisioner) dropRole(ctx context.Context, c conn, name, ident string) (reopened []ReopenedDatabase, err error) {
	if _, err := c.Exec(ctx, "ALTER ROLE "+ident+" NOLOGIN"); err != nil {
		return nil, fmt.Errorf("disable role login: %w", err)
	}

	if err := terminateSessions(ctx, c, terminateRoleSessionsSQL, name); err != nil {
		return nil, err
	}

	databases, err := roleDependentDatabases(ctx, c, name)
	if err != nil {
		return nil, err
	}

	for _, database := range databases {
		if database.allowsConnect {
			if err := p.dropOwnedIn(ctx, database.name, ident); err != nil {
				return reconnected, err
			}

			continue
		}

		opened, restored, err := p.dropOwnedInClosed(ctx, c, database.name, ident)
		if opened {
			reopened = append(reopened, ReopenedDatabase{Name: database.name, Restored: restored})
		}

		if err != nil {
			return reopened, err
		}
	}

	if _, err := c.Exec(ctx, "DROP OWNED BY "+ident); err != nil {
		return reopened, fmt.Errorf("revoke role privileges: %w", err)
	}

	if _, err := c.Exec(ctx, "DROP ROLE IF EXISTS "+ident); err != nil {
		return reopened, fmt.Errorf("drop role: %w", err)
	}

	return reopened, nil
}

// roleDependentDatabases runs roleDependentDatabasesSQL.
func roleDependentDatabases(ctx context.Context, c conn, name string) ([]dependentDatabase, error) {
	var (
		names  []string
		allows []bool
	)

	if err := c.QueryRow(ctx, roleDependentDatabasesSQL, name).Scan(&names, &allows); err != nil {
		return nil, fmt.Errorf("list databases depending on role: %w", err)
	}

	if len(names) != len(allows) {
		return nil, fmt.Errorf("list databases depending on role: %d names but %d connection flags", len(names), len(allows))
	}

	out := make([]dependentDatabase, 0, len(names))
	for i, n := range names {
		out = append(out, dependentDatabase{name: n, allowsConnect: allows[i]})
	}

	return out, nil
}

// dropOwnedInClosed revokes the role's dependencies in database, which
// refuses connections (datallowconn false). Its owner can set that after
// granting to the role (security review R-02), so the admin opens it with
// ALTER DATABASE ... ALLOW_CONNECTIONS true over c, runs DROP OWNED there,
// and always closes it again: the restore is deferred and runs on a
// context detached from ctx, with its own bound, so a failed DROP OWNED or
// a cancelled reconcile still restores it. opened reports whether the
// database was opened and restored whether it was closed again; a failed
// restore is returned as an error naming the database, joined with any
// earlier error. template0 is never opened.
func (p *Provisioner) dropOwnedInClosed(ctx context.Context, c conn, database, ident string) (opened, restored bool, err error) {
	if database == templateDatabase {
		return false, false, fmt.Errorf("role has a dependency in database %q, which refuses connections and is never opened; "+
			"revoke it by hand", database)
	}

	dbIdent := pgx.Identifier{database}.Sanitize()

	if _, err := c.Exec(ctx, "ALTER DATABASE "+dbIdent+" ALLOW_CONNECTIONS true"); err != nil {
		return false, false, fmt.Errorf("database %q refuses connections and could not be opened to revoke the role's grants there: %w",
			database, err)
	}

	defer func() {
		restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), restoreTimeout)
		defer cancel()

		if _, rerr := c.Exec(restoreCtx, "ALTER DATABASE "+dbIdent+" ALLOW_CONNECTIONS false"); rerr != nil {
			restored = false
			err = errors.Join(err, fmt.Errorf("restore ALLOW_CONNECTIONS false on database %q: %w", database, rerr))

			return
		}

		restored = true
	}()

	return true, false, p.dropOwnedIn(ctx, database, ident)
}

// dropOwnedIn runs DROP OWNED BY ident in database, connected as the admin
// with the provisioner's admin settings (startup parameters pinned by
// adminConnConfig, so the database's own ALTER DATABASE ... SET values,
// written by its owner, do not apply). database comes from pg_database and
// is set on the parsed configuration, never formatted into a connection
// string. The session's role is reset to the admin before DROP OWNED, so
// a role default set on the database by its owner does not apply
// (assumeSessionIdentity). Errors name the database.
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

	if err := assumeSessionIdentity(ctx, dc, database); err != nil {
		return err
	}

	if _, err := dc.Exec(ctx, "DROP OWNED BY "+ident); err != nil {
		return fmt.Errorf("revoke role privileges in database %q: %w", database, err)
	}

	return nil
}

// assumeSessionIdentity runs SET ROLE NONE on c, connected to database,
// and confirms that current_user is then session_user (the admin). It
// fails with ErrAdminIdentityChanged, naming the database, when it is
// not; nothing else may run in the session then (security review RR-01).
// role is deliberately not pinned as a startup parameter: SET ROLE NONE
// followed by the check covers it without depending on how the server
// treats role at startup.
func assumeSessionIdentity(ctx context.Context, c conn, database string) error {
	if _, err := c.Exec(ctx, resetRoleSQL); err != nil {
		return fmt.Errorf("reset role in database %q: %w", database, err)
	}

	var isSessionUser bool

	if err := c.QueryRow(ctx, sessionIdentitySQL).Scan(&isSessionUser); err != nil {
		return fmt.Errorf("check session identity in database %q: %w", database, err)
	}

	if !isSessionUser {
		return fmt.Errorf("%w: current_user differs from session_user in database %q after SET ROLE NONE",
			ErrAdminIdentityChanged, database)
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
