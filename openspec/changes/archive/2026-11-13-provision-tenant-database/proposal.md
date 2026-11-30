# Proposal: provision-tenant-database

## Why

Each tenant's headscale instance needs its own Postgres database and credentials so that one tenant's data and credentials can never reach another's. Headscale already supports Postgres per instance (`hscontrol/types/config.go`, `DatabaseConfig`); what is missing is per-tenant provisioning on a shared server (decision 3a).

## What Changes

- The operator reads Postgres admin credentials from an operator-configured Secret reference (never inline).
- For each Tenant it idempotently creates role and database `hs_<tenant>` (hyphens mapped to underscores) with a random password, makes the role the database owner, and runs `REVOKE CONNECT ... FROM PUBLIC`.
- It writes a `headscale-db` Secret into `tenant-<name>` and sets a `DatabaseReady` condition, requeueing on failure.
- `deploy/overlays/dev` adds a single-instance Postgres StatefulSet; `controlplane/hack/dev-secrets.sh` generates its admin Secret at install time, so no Secret data is committed.
- Integration tests against an ephemeral Postgres prove tenant A's role cannot connect to tenant B's database.

## Capabilities

### New Capabilities

- `tenant-database`: per-tenant Postgres role, database and credential Secret on an operator-supplied server, and the dev Postgres overlay.

### Modified Capabilities

None.

## Impact

- New code in `controlplane/` (Postgres provisioner, reconciler stage), `deploy/overlays/dev`, `controlplane/hack/dev-secrets.sh`.
- New dependency in the control plane module: a Postgres driver.
- The shared Postgres server is a shared failure domain (accepted risk in assessment.md).
- Depends on: add-tenant-operator-foundation. Enables: provision-tenant-headscale-instance.
- Scenario ownership: contributes to SC-11 (role cannot connect to another tenant's database).
