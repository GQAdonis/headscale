# Spec Delta: tenant-instance

## ADDED Requirements

### Requirement: Admin API key expiration is positive
The operator MUST refuse to start when `--api-key-expiration` is zero or negative, in any accepted unit, and SHALL name the flag in the error.

#### Scenario: Zero expiration refused
- **WHEN** the operator is started with `--api-key-expiration=0d`
- **THEN** it exits with an error naming `--api-key-expiration` and does not reconcile any Tenant

#### Scenario: Positive expiration accepted
- **WHEN** the operator is started with `--api-key-expiration=90d`
- **THEN** it starts normally

### Requirement: Admin key write failure recovery
If writing Secret `headscale-admin` fails after a new admin API key was minted, the system MUST NOT leave that key valid and untracked. It SHALL expire the key, or record its non-secret prefix and expire it on the next reconcile, and the key value MUST NOT be logged.

#### Scenario: Secret write fails after mint
- **WHEN** the operator mints an admin key and the `headscale-admin` Secret write fails
- **THEN** that key is expired in the tenant instance before or during the next reconcile, the next successful reconcile leaves exactly one valid operator-minted admin key, and no log or event contains the key value

#### Scenario: Stable status after replacement
- **WHEN** an admin key has been replaced successfully and the Tenant is reconciled again without changes
- **THEN** the `AdminKeyReady` condition message and status are unchanged by that reconcile
