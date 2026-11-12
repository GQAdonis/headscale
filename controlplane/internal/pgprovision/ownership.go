package pgprovision

import (
	"context"
	"errors"
	"fmt"
	"regexp"
)

// Security review 6.4, M4 and H3: a tenant database is bound to the Tenant
// object (by UID) that created it, and each tenant role holds a bounded
// share of the server's connections.

// OwnerCommentPrefix starts the database comment that records the owning
// Tenant UID: COMMENT ON DATABASE hs_<t> IS 'tenancy.know-me.tools/tenant-uid=<uid>'.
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
	// ErrForeignDatabase means hs_<t> exists but is not stamped with this
	// Tenant's UID (left over from a deleted Tenant of the same name, or
	// created by someone else). The role is not modified.
	ErrForeignDatabase = errors.New("database belongs to another tenant object")
	// ErrCapacity means creating one more tenant role would let tenant
	// connection limits exceed the server's max_connections budget.
	ErrCapacity = errors.New("postgres connection capacity exhausted")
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

// checkOwner refuses a database stamped with anything other than ownerUID,
// including no stamp at all.
func checkOwner(info databaseInfo, name, ownerUID string) error {
	if !info.exists || info.comment == OwnerComment(ownerUID) {
		return nil
	}

	return fmt.Errorf("%w: database %s is not stamped %s", ErrForeignDatabase, name, OwnerComment(ownerUID))
}

// stampOwner records ownerUID on the database. COMMENT takes no bind
// parameters; the validated UID is passed as a literal through pgx's
// client-side quoting (simple protocol), like the role password.
func stampOwner(ctx context.Context, c conn, ident, ownerUID string) error {
	if _, err := c.Exec(ctx, "COMMENT ON DATABASE "+ident+" IS $1", queryExecModeSimple, OwnerComment(ownerUID)); err != nil {
		return fmt.Errorf("stamp owner uid: %w", err)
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
