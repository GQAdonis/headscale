// Package pgprovision creates one Postgres login role and one database per
// tenant on a shared, operator-supplied server (decision 3a).
//
// Security properties, in order of importance:
//
//   - Identifiers are validated against IdentifierPattern before any SQL
//     runs, and are always quoted with pgx.Identifier.Sanitize.
//   - The tenant password never travels to the server: the provisioner sends
//     a SCRAM-SHA-256 verifier computed client side, passed as a literal
//     through pgx's own client-side quoting (simple protocol), never by string
//     formatting. A server with log_statement=ddl therefore logs only the
//     verifier.
//   - Errors never carry the admin or tenant password: the connection string
//     is built without the password, and any error whose text contains
//     credential material is replaced by a generic one.
//
// The package logs only bounded retries of a concurrent catalog update,
// through the logr logger carried by the context; it never logs
// credential material.
package pgprovision

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Keys of the operator-supplied admin Secret. Only host, user and password
// are required.
//
//nolint:gosec // G101: Secret key names, not credentials.
const (
	AdminKeyHost     = "host"
	AdminKeyPort     = "port"
	AdminKeyUser     = "user"
	AdminKeyPassword = "password"
	AdminKeySSLMode  = "sslmode"
	AdminKeyDBName   = "dbname"
)

// Defaults for optional admin Secret keys.
const (
	DefaultPort    = 5432
	DefaultSSLMode = "require"
	DefaultDBName  = "postgres"
)

const (
	connectTimeoutSeconds = "10"
	applicationName       = "headscale-controlplane"
	redacted              = "[REDACTED]"

	// Server-side bounds on every statement the provisioner runs (security
	// review 6.4, N1): a stuck lock or a slow server cannot pin a reconcile
	// worker. Sent as startup parameters, so they hold for the whole
	// session.
	statementTimeout = "30s"
	lockTimeout      = "10s"

	// Settings pinned on every admin session (security review R-02). A
	// tenant role owns its database and can ALTER DATABASE ... SET, and
	// those per-database defaults apply to every session opened there,
	// the admin's included, unless the client sends its own value: startup
	// parameters take precedence over database and role defaults. Drop
	// opens other tenants' databases to revoke grants, so it must not run
	// under GUCs they chose: a read-only default would fail DROP OWNED,
	// and a search_path naming a tenant schema would resolve unqualified
	// names there.
	adminDefaultTransactionReadOnly = "off"
	adminSearchPath                 = "pg_catalog"
)

// sslModes are the libpq sslmode values pgx accepts.
var sslModes = []string{"disable", "allow", "prefer", "require", "verify-ca", "verify-full"}

// ErrAdminSecretInvalid reports an admin Secret that is missing required
// keys or holds malformed values. Its message names keys, never values.
var ErrAdminSecretInvalid = errors.New("postgres admin secret is invalid")

// Password is a credential. Its String and GoString methods redact it, so
// formatting a struct that holds one (%v, %+v, %#v) does not leak it.
type Password string

// String implements fmt.Stringer.
func (Password) String() string { return redacted }

// GoString implements fmt.GoStringer.
func (Password) GoString() string { return redacted }

// AdminConfig holds the admin connection settings read from the admin
// Secret.
type AdminConfig struct {
	Host     string
	Port     int
	User     string
	Password Password
	// SSLMode is a libpq sslmode value.
	SSLMode string
	// DBName is the maintenance database the provisioner connects to.
	DBName string
}

// ParseAdminSecret builds an AdminConfig from admin Secret data. Values
// other than the password are trimmed of surrounding whitespace.
func ParseAdminSecret(data map[string][]byte) (AdminConfig, error) {
	value := func(key string) string { return strings.TrimSpace(string(data[key])) }

	cfg := AdminConfig{
		Host:     value(AdminKeyHost),
		Port:     DefaultPort,
		User:     value(AdminKeyUser),
		Password: Password(data[AdminKeyPassword]),
		SSLMode:  DefaultSSLMode,
		DBName:   DefaultDBName,
	}

	var missing []string

	for key, v := range map[string]string{AdminKeyHost: cfg.Host, AdminKeyUser: cfg.User, AdminKeyPassword: string(cfg.Password)} {
		if v == "" {
			missing = append(missing, key)
		}
	}

	if len(missing) > 0 {
		slices.Sort(missing)

		return AdminConfig{}, fmt.Errorf("%w: missing or empty keys %s", ErrAdminSecretInvalid, strings.Join(missing, ", "))
	}

	if raw := value(AdminKeyPort); raw != "" {
		port, err := strconv.Atoi(raw)
		if err != nil || port < 1 || port > 65535 {
			return AdminConfig{}, fmt.Errorf("%w: key %s is not a TCP port", ErrAdminSecretInvalid, AdminKeyPort)
		}

		cfg.Port = port
	}

	if raw := value(AdminKeySSLMode); raw != "" {
		if !slices.Contains(sslModes, raw) {
			return AdminConfig{}, fmt.Errorf("%w: key %s must be one of %s",
				ErrAdminSecretInvalid, AdminKeySSLMode, strings.Join(sslModes, ", "))
		}

		cfg.SSLMode = raw
	}

	if raw := value(AdminKeyDBName); raw != "" {
		cfg.DBName = raw
	}

	return cfg, nil
}

// Address returns host:port.
func (c AdminConfig) Address() string {
	return net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
}

// connConfig returns a pgx configuration for user/password on database at
// the admin server's address. The password is set on the parsed config, not
// placed in the connection string, so parse errors cannot echo it.
func (c AdminConfig) connConfig(user string, password Password, database string) (*pgx.ConnConfig, error) {
	query := url.Values{}
	query.Set("sslmode", c.SSLMode)
	query.Set("connect_timeout", connectTimeoutSeconds)
	query.Set("application_name", applicationName)

	u := url.URL{
		Scheme:   "postgres",
		User:     url.User(user),
		Host:     c.Address(),
		Path:     "/" + database,
		RawQuery: query.Encode(),
	}

	cfg, err := pgx.ParseConfig(u.String())
	if err != nil {
		return nil, fmt.Errorf("parse connection settings for %s: %w", c.Address(), err)
	}

	cfg.Password = string(password)
	cfg.RuntimeParams["statement_timeout"] = statementTimeout
	cfg.RuntimeParams["lock_timeout"] = lockTimeout

	return cfg, nil
}

// adminConnConfig connects as the admin role to database, with
// default_transaction_read_only and search_path pinned as startup
// parameters (see adminDefaultTransactionReadOnly). Ensure, Drop,
// dropOwnedIn and DisableLogin all connect through it.
func (c AdminConfig) adminConnConfig(database string) (*pgx.ConnConfig, error) {
	cfg, err := c.connConfig(c.User, c.Password, database)
	if err != nil {
		return nil, err
	}

	cfg.RuntimeParams["default_transaction_read_only"] = adminDefaultTransactionReadOnly
	cfg.RuntimeParams["search_path"] = adminSearchPath

	return cfg, nil
}
