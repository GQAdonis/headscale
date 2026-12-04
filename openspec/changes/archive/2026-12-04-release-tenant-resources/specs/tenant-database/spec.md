# Spec Delta: tenant-database

## ADDED Requirements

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
