# Design: provision-tenant-database

## Context

See proposal.md. The operator connects to one Postgres server with admin credentials supplied by the cluster operator (decision 3a). Tenant names are already validated as DNS labels of at most 40 characters (tenant-model), so `hs_<name>` is at most 43 characters and contains only `[a-z0-9_]`.

## Goals / Non-Goals

**Goals:** one role and one database per tenant; credentials only in the tenant namespace; idempotent, injection-safe provisioning; a dev Postgres with no committed credentials.

**Non-Goals:** backup/restore, password rotation, dropping databases (deletion is unsupported), high-availability Postgres, SQLite tenants.

## Decisions

1. **Operator-supplied admin Secret (3a).** The operator flag/config names a Secret (namespace/name, keys for host, port, user, password, sslmode). Rejected: bundling a Postgres operator (scope and ops cost); one shared headscale database (no isolation).
2. **Identifiers are always quoted** with the driver's identifier-quoting function and passwords are passed as literals through the driver's quoting, never string-formatted. Names are also validated against `^hs_[a-z0-9_]{1,40}$` before use, as defense in depth.
3. **Idempotence and password stability.** If the tenant's `headscale-db` Secret exists, its password is reused and the role's password is re-asserted with `ALTER ROLE`. If the Secret is missing (first run, or lost), a new random password (at least 32 bytes from `crypto/rand`) is generated, set on the role, then written to the Secret. `CREATE ROLE`/`CREATE DATABASE` run only when absent (checked via catalog queries, since `CREATE DATABASE` has no `IF NOT EXISTS`).
4. **Least privilege.** The tenant role is `LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE`, owns only its database, and `CONNECT` is revoked from `PUBLIC` on that database. As a result another tenant's role cannot connect, while the admin role still can.
5. **Secrets never logged.** Errors are wrapped without the DSN; the password never appears in logs, events or Tenant status.
6. **Dev overlay.** A single Postgres StatefulSet; `controlplane/hack/dev-secrets.sh` creates the admin Secret with a random password via `kubectl create secret`, so the repo carries only the reference (constraint `no-credentials-in-deploy`).

## Task ownership and acceptance

| Task | Role | Accepted when (spec requirement) |
|---|---|---|
| 2.1 | controlplane-engineer | Per-tenant role and database; Injection-safe identifiers; Connect restricted to the owning role |
| 2.2 | controlplane-engineer | Tenant database credential Secret; Database readiness |
| 2.3 | controlplane-engineer | Admin credentials by reference; Dev Postgres overlay |
| 2.4 | controlplane-engineer | Connect restricted to the owning role (cross-tenant test) |

No core-engineer task.

## Risks / Trade-offs

- [Admin credentials give the operator superuser-like power over all tenant databases] → Admin Secret readable only by the operator ServiceAccount; covered by threat model task 6.3.
- [Shared server is a single failure domain] → Accepted; documented in change 7.
- [Lost tenant Secret resets the password] → Instance restarts with the new Secret; documented as recovery behavior.

## Migration Plan

Greenfield. Rollback leaves created roles and databases in place; they are reused on the next reconcile.
