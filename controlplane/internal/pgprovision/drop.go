package pgprovision

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// ErrRoleOwnsRetainedDatabase means role hs_<t> carries this Tenant's stamp
// but owns database hs_<t>, which does not and is therefore kept. The role
// cannot be dropped while it owns a database, so nothing is dropped; an
// operator resolves it (stamping the database if it is the Tenant's, see
// the upgrade notes in deploy/base/README.md, or reassigning it).
var ErrRoleOwnsRetainedDatabase = errors.New("tenant role owns a database that is not stamped for this tenant")

// DropResult reports what Drop did with database and role hs_<t>. A
// "skipped" object exists but its ownership stamp does not carry the
// Tenant's UID (another UID, or none): it is left untouched and is not an
// error. All false means neither object existed.
type DropResult struct {
	DatabaseDropped         bool
	RoleDropped             bool
	DatabaseSkippedNotOwned bool
	RoleSkippedNotOwned     bool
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

// dropPlan is the decision Drop makes, before anything is modified.
type dropPlan struct {
	dropDatabase bool
	dropRole     bool
	result       DropResult
}

// planDrop decides which of database and role name are this Tenant's: only
// an object whose stamp is OwnerComment(ownerUID) is dropped. Unlike
// checkOwnership (Ensure), an unstamped database is never attributed
// through its owner role: teardown is destructive, so it needs the stamp.
func planDrop(role roleInfo, db databaseInfo, name, ownerUID string) (dropPlan, error) {
	want := OwnerComment(ownerUID)

	var plan dropPlan

	if db.exists {
		plan.dropDatabase = db.comment == want
		plan.result.DatabaseSkippedNotOwned = !plan.dropDatabase
	}

	if role.exists {
		plan.dropRole = role.comment == want
		plan.result.RoleSkippedNotOwned = !plan.dropRole
	}

	if plan.dropRole && plan.result.DatabaseSkippedNotOwned && db.owner == name {
		return dropPlan{}, fmt.Errorf("%w: role %s owns database %s, which is not stamped %s",
			ErrRoleOwnsRetainedDatabase, name, name, want)
	}

	return plan, nil
}

// Drop tears down the tenant's database and role name: it terminates the
// sessions on the database and drops it, then terminates the role's
// sessions, revokes what was granted to it (DROP OWNED, run in the admin's
// maintenance database, which never removes databases) and drops it.
//
// Only an object whose ownership stamp carries ownerUID is touched. An
// object with another or no stamp is reported as skipped, not an error, and
// survives; an absent object is a no-op, so Drop is idempotent. A role
// stamped for this Tenant that owns a database not stamped for it returns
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
		if err := dropRole(ctx, c, name, ident); err != nil {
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

// dropRole terminates the role's remaining sessions, revokes privileges
// granted to it on shared objects (an out-of-band GRANT CONNECT on another
// tenant's database would otherwise block DROP ROLE) and drops it.
func dropRole(ctx context.Context, c conn, name, ident string) error {
	if err := terminateSessions(ctx, c, terminateRoleSessionsSQL, name); err != nil {
		return err
	}

	if _, err := c.Exec(ctx, "DROP OWNED BY "+ident); err != nil {
		return fmt.Errorf("revoke role privileges: %w", err)
	}

	if _, err := c.Exec(ctx, "DROP ROLE IF EXISTS "+ident); err != nil {
		return fmt.Errorf("drop role: %w", err)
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
