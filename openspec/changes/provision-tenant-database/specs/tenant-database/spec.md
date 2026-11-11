# Spec Delta: tenant-database

## Purpose

Gives each tenant its own Postgres role and database on a shared, operator-supplied server, with credentials confined to the tenant's namespace.

## ADDED Requirements

### Requirement: Admin credentials by reference
The operator SHALL read Postgres admin connection settings only from a Secret named in its configuration, and MUST NOT accept admin credentials inline in manifests, flags or the Tenant resource.

#### Scenario: Missing admin Secret
- **WHEN** the configured admin Secret does not exist
- **THEN** each Tenant reports `DatabaseReady=False` with a reason naming the missing Secret reference, and no database is created

### Requirement: Per-tenant role and database
For each Tenant the system SHALL ensure a login role and a database both named `hs_<name>` (hyphens mapped to underscores), with the role owning the database and holding no superuser, create-database or create-role privilege. Provisioning MUST be idempotent.

#### Scenario: First reconcile
- **WHEN** Tenant `team-a` is reconciled for the first time
- **THEN** role `hs_team_a` and database `hs_team_a` exist and the role owns the database

#### Scenario: Repeated reconcile
- **WHEN** the same Tenant is reconciled again or the operator restarts
- **THEN** no error occurs, no second role or database is created, and the stored password still authenticates

### Requirement: Connect restricted to the owning role
Each tenant database MUST have `CONNECT` revoked from `PUBLIC`, so that no other tenant's role can connect to it.

#### Scenario: Cross-tenant connection denied
- **WHEN** alpha's role tries to connect to database `hs_bravo`
- **THEN** Postgres rejects the connection with a permission error

#### Scenario: Denial is role-specific
- **WHEN** the admin role connects to `hs_bravo`
- **THEN** the connection succeeds

### Requirement: Injection-safe identifiers
The provisioner MUST quote every SQL identifier and literal through the driver's quoting functions and MUST reject any derived identifier that does not match `hs_[a-z0-9_]+`.

#### Scenario: Unexpected identifier refused
- **WHEN** the provisioner is called with an identifier containing a quote or semicolon
- **THEN** it returns an error without executing any SQL

### Requirement: Tenant database credential Secret
The system SHALL store the tenant database connection settings and a random password of at least 32 bytes of entropy in a Secret named `headscale-db` in `tenant-<name>`, and MUST NOT write the password to logs, events or Tenant status.

#### Scenario: Secret written to tenant namespace only
- **WHEN** Tenant `alpha` is provisioned
- **THEN** Secret `headscale-db` exists in `tenant-alpha`, no copy exists in any other tenant namespace, and operator logs and the Tenant status contain no password

### Requirement: Database readiness
The system SHALL set a `DatabaseReady` condition on the Tenant: `True` after the role, database, revoke and Secret all succeed, otherwise `False` with a reason, and SHALL requeue on failure.

#### Scenario: Postgres unavailable
- **WHEN** the Postgres server is unreachable during reconcile
- **THEN** `DatabaseReady` is `False`, the Tenant is not Ready, and the reconcile is retried later

### Requirement: Dev Postgres overlay
`deploy/overlays/dev` SHALL run a single Postgres StatefulSet whose admin Secret is generated at install time by `controlplane/hack/dev-secrets.sh`; the repository MUST NOT contain that Secret's data.

#### Scenario: Dev overlay renders without credentials
- **WHEN** `kustomize build deploy/overlays/dev` runs
- **THEN** it succeeds and contains a Postgres StatefulSet and no Secret with `data` or `stringData`
