# tenant-database Specification

## Purpose
Gives each tenant its own Postgres role and database on a shared, operator-supplied server, with credentials confined to the tenant's namespace.

## Requirements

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
Each tenant database MUST have `CONNECT` revoked from `PUBLIC`, so that no other tenant's role can connect to it. On every reconcile the system SHALL also revoke `CONNECT` from any explicitly granted role other than the owning role and the admin role.

#### Scenario: Cross-tenant connection denied
- **WHEN** alpha's role tries to connect to database `hs_bravo`
- **THEN** Postgres rejects the connection with a permission error

#### Scenario: Denial is role-specific
- **WHEN** the admin role connects to `hs_bravo`
- **THEN** the connection succeeds

#### Scenario: Explicit cross-tenant grant removed
- **WHEN** `GRANT CONNECT ON DATABASE hs_bravo TO hs_alpha` is executed out of band and Tenant `bravo` is reconciled again
- **THEN** after the reconcile, alpha's role cannot connect to `hs_bravo`, and bravo's own role still can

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

### Requirement: Bounded provisioning lock wait
The provisioner MUST bound its wait for the provisioning advisory lock by the reconcile deadline, using a default bound when the reconcile has no deadline. A wait that hits the bound SHALL be reported as an error and retried later, and MUST NOT block indefinitely or be treated as success.

#### Scenario: Lock held by another session
- **WHEN** another session holds the provisioning advisory lock and does not release it while a Tenant is reconciled
- **THEN** the provisioner returns a lock-busy error within the bound, `DatabaseReady` is `False` with a reason naming lock contention, and the reconcile is requeued

#### Scenario: Deadline-free context still bounded
- **WHEN** the provisioner is called with a context that has no deadline while the lock is held elsewhere
- **THEN** it returns the lock-busy error after the default bound instead of waiting indefinitely

### Requirement: Serialized PUBLIC revoke
The system SHALL execute the `REVOKE CONNECT … FROM PUBLIC` step while holding the provisioning advisory lock, and SHALL retry a concurrent-update failure (SQLSTATE XX000) a bounded number of times with a log entry for each retry before reporting an error.

#### Scenario: Concurrent provisioning
- **WHEN** five Tenants are provisioned concurrently against one Postgres server
- **THEN** all five reach `DatabaseReady=True` and no XX000 error is surfaced as a failed condition

#### Scenario: Persistent failure surfaced
- **WHEN** the revoke fails with XX000 on every bounded retry
- **THEN** the provisioner returns an error and `DatabaseReady` is `False`; it never reports success

### Requirement: Tenant database teardown
When a Tenant is purged, the system SHALL terminate the sessions on its database and then drop the database and its role, under the provisioning advisory lock with a bounded wait. It MUST NOT drop a database or role whose ownership stamp lacks this Tenant's UID, and SHALL report such objects as "skipped: not owned" rather than as an error.

#### Scenario: Owned objects dropped
- **WHEN** Tenant `gamma`, whose `hs_gamma` database and role carry gamma's UID stamp, is purged while a session is connected to `hs_gamma`
- **THEN** the session is terminated, and database `hs_gamma` and role `hs_gamma` no longer exist

#### Scenario: Foreign or unstamped objects skipped
- **WHEN** the teardown runs for a Tenant whose `hs_<name>` database or role carries another UID or no stamp
- **THEN** those objects still exist afterwards and the result is "skipped: not owned", not an error

#### Scenario: Already absent
- **WHEN** the teardown runs again after the database and role were already dropped
- **THEN** it succeeds without executing a drop

#### Scenario: Lock timeout surfaced
- **WHEN** the provisioning advisory lock is held elsewhere beyond the bound during teardown
- **THEN** the teardown returns an error, nothing is dropped, and the Tenant's purge reports `PurgeFailed`

#### Scenario: Other tenants unaffected
- **WHEN** Tenant `gamma` is purged
- **THEN** databases and roles `hs_alpha` and `hs_bravo` still exist and alpha's role still connects to `hs_alpha`
