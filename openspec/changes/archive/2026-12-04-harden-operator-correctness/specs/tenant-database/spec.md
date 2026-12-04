# Spec Delta: tenant-database

## MODIFIED Requirements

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

## ADDED Requirements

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
