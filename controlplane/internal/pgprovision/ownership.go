package pgprovision

import (
	"context"
	"errors"
	"fmt"
	"regexp"
)

// Security review 6.4, M4 and H3: a tenant role and database are bound to
// the Tenant object (by UID) that created them, and each tenant role holds
// a bounded share of the server's connections.
//
// Re-review 6.6, NM1: CREATE DATABASE cannot run in a transaction, so the
// database stamp can be lost if the operator is interrupted between CREATE
// DATABASE and COMMENT ON DATABASE. The role is therefore stamped first, in
// the same transaction that creates it, and an unstamped database is
// accepted (and then stamped) only when it is owned by a role carrying this
// Tenant's UID. See ownership rules in checkOwnership.

// OwnerCommentPrefix starts the role and database comment that records the
// owning Tenant UID:
// COMMENT ON ROLE|DATABASE hs_<t> IS 'tenancy.know-me.tools/tenant-uid=<uid>'.
const OwnerCommentPrefix = "tenancy.know-me.tools/tenant-uid="

// Connection budget per tenant role (CONNECTION LIMIT).
const (
	// DefaultConnectionLimit is --tenant-db-connection-limit's default.
	DefaultConnectionLimit = 8
	// MinConnectionLimit leaves headscale at least one pooled connection
	// (the pool is rendered as limit-1, see hsconfig).
	MinConnectionLimit = 2
	// capacityHeadroom is kept free for the admin role and maintenance on
	// top of superuser_reserved_connections.
	capacityHeadroom = 5
)

// Errors for databases and roles the provisioner refuses to touch. Both are
// permanent: only an operator action resolves them.
var (
	// ErrForeignDatabase means role or database hs_<t> exists but is not
	// provably this Tenant's (stamped with another UID, or unstamped in a
	// way checkOwnership cannot attribute: left over from a deleted Tenant
	// of the same name, created by someone else, or created by an operator
	// version that did not stamp). Nothing is modified.
	ErrForeignDatabase = errors.New("database or role belongs to another tenant object")
	// ErrCapacity means creating one more tenant role would let tenant
	// connection limits exceed the server's max_connections budget.
	ErrCapacity = errors.New("postgres connection capacity exhausted")
	// ErrCapacityLockBusy means another session held the provisioning
	// advisory lock past the bounded wait (lock_timeout derived from the
	// reconcile deadline, or DefaultLockWait). Unlike the other errors
	// here it is transient: the caller retries with backoff.
	ErrCapacityLockBusy = errors.New("postgres provisioning lock busy (lock contention); retry")
	// ErrInvalidOwner means the owner UID is not a UUID.
	ErrInvalidOwner = errors.New("invalid tenant owner uid")
	// ErrInvalidConnectionLimit means the connection limit is below
	// MinConnectionLimit.
	ErrInvalidConnectionLimit = errors.New("invalid tenant connection limit")
)

// uidPattern is a Kubernetes object UID (RFC 4122 text form, lowercase).
var uidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// ValidateOwnerUID reports whether uid may be stamped on a database. The
// value is a Kubernetes UID, so it is not secret and may be quoted.
func ValidateOwnerUID(uid string) error {
	if !uidPattern.MatchString(uid) {
		return fmt.Errorf("%w: %q is not a UUID", ErrInvalidOwner, uid)
	}

	return nil
}

// ValidateConnectionLimit reports whether limit is a usable per-role
// connection limit.
func ValidateConnectionLimit(limit int) error {
	if limit < MinConnectionLimit {
		return fmt.Errorf("%w: %d is below %d", ErrInvalidConnectionLimit, limit, MinConnectionLimit)
	}

	return nil
}

// OwnerComment is the database comment that binds it to ownerUID.
func OwnerComment(ownerUID string) string {
	return OwnerCommentPrefix + ownerUID
}

// databaseInfo is what the provisioner needs to know about hs_<t>.
type databaseInfo struct {
	exists  bool
	owner   string
	comment string
}

func lookupDatabase(ctx context.Context, c conn, name string) (databaseInfo, error) {
	var info databaseInfo

	err := c.QueryRow(ctx,
		`SELECT pg_catalog.pg_get_userbyid(datdba),
		        COALESCE(pg_catalog.shobj_description(oid, 'pg_database'), '')
		   FROM pg_catalog.pg_database WHERE datname = $1`,
		name,
	).Scan(&info.owner, &info.comment)

	switch {
	case isNoRows(err):
		return databaseInfo{}, nil
	case err != nil:
		return databaseInfo{}, fmt.Errorf("look up database: %w", err)
	}

	info.exists = true

	return info, nil
}

// checkOwnership decides, before anything is modified, whether role and
// database name may be reconciled for ownerUID. want is OwnerComment(ownerUID).
//
//   - A role stamped with any other value is refused.
//   - A database stamped with another value is refused.
//   - A database stamped want is accepted; an unstamped role next to it is
//     this Tenant's (created before roles were stamped) and is stamped by
//     ensureRole.
//   - An unstamped database is accepted only when it is owned by the role
//     and the role is stamped want: the role is stamped in the transaction
//     that creates it, so this is an interrupted create by this Tenant (or a
//     pre-stamp database whose role an operator stamped by hand, see the
//     upgrade notes in deploy/base/README.md). ensureDatabase then stamps it.
//   - No database: an existing unstamped role is refused (it cannot be
//     attributed to this Tenant, and reconciling it would reset its
//     password).
func checkOwnership(role roleInfo, db databaseInfo, name, ownerUID string) error {
	want := OwnerComment(ownerUID)
	roleOurs := role.exists && role.comment == want

	if role.exists && role.comment != "" && !roleOurs {
		return fmt.Errorf("%w: role %s is not stamped %s", ErrForeignDatabase, name, want)
	}

	switch {
	case !db.exists:
		if role.exists && !roleOurs {
			return fmt.Errorf("%w: role %s exists without stamp %s and has no database", ErrForeignDatabase, name, want)
		}
	case db.comment == want:
	case db.comment == "":
		if !roleOurs || db.owner != name {
			return fmt.Errorf("%w: database %s is not stamped and is not owned by role %s stamped %s",
				ErrForeignDatabase, name, name, want)
		}
	default:
		return fmt.Errorf("%w: database %s is not stamped %s", ErrForeignDatabase, name, want)
	}

	return nil
}

// stampOwner records ownerUID on the database. COMMENT takes no bind
// parameters; the validated UID is passed as a literal through pgx's
// client-side quoting (simple protocol), like the role password.
func stampOwner(ctx context.Context, c conn, ident, ownerUID string) error {
	if _, err := c.Exec(ctx, "COMMENT ON DATABASE "+ident+" IS $1", queryExecModeSimple, OwnerComment(ownerUID)); err != nil {
		return fmt.Errorf("stamp database owner uid: %w", err)
	}

	return nil
}

// stampRole records ownerUID on the role, quoted like stampOwner.
func stampRole(ctx context.Context, c conn, ident, ownerUID string) error {
	if _, err := c.Exec(ctx, "COMMENT ON ROLE "+ident+" IS $1", queryExecModeSimple, OwnerComment(ownerUID)); err != nil {
		return fmt.Errorf("stamp role owner uid: %w", err)
	}

	return nil
}

// checkCapacity refuses to create one more tenant role when every tenant
// role (hs_*) using its full connection limit, plus the new one, would not
// fit in max_connections minus the superuser reservation and a headroom.
func checkCapacity(ctx context.Context, c conn, limit int) error {
	var maxConns, reserved, roles int

	err := c.QueryRow(ctx,
		`SELECT current_setting('max_connections')::int,
		        current_setting('superuser_reserved_connections')::int,
		        (SELECT count(*)::int FROM pg_catalog.pg_roles WHERE rolname LIKE 'hs\_%')`,
	).Scan(&maxConns, &reserved, &roles)
	if err != nil {
		return fmt.Errorf("read connection capacity: %w", err)
	}

	budget := maxConns - reserved - capacityHeadroom
	if (roles+1)*limit > budget {
		return fmt.Errorf("%w: %d tenant roles plus one at CONNECTION LIMIT %d exceed %d usable connections "+
			"(max_connections %d - superuser_reserved_connections %d - headroom %d)",
			ErrCapacity, roles, limit, budget, maxConns, reserved, capacityHeadroom)
	}

	return nil
}
