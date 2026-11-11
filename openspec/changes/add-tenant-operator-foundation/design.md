# Design: add-tenant-operator-foundation

## Context

See proposal.md for motivation. Constraints that shape this design: headscale is single-tailnet; gRPC was removed (`560b6d81`), so the admin surface is HTTP `/api/v1` with the generated client `gen/client/v1`; Go's `./...` from the repo root skips nested modules; `.kbd-orchestrator/constraints.md` adds `controlplane-*`, `deploy-renders`, `no-credentials-in-deploy` and `controlplane-isolated-from-core`. Operator decisions: 1a 2a 3a 4b 5a 6a 7a 8a (plan.md).

## Goals / Non-Goals

**Goals:** a stable Tenant API, deterministic derived identifiers, race-free disjoint prefix allocation, a deletion guard, and deploy/CI guardrails that the later changes reuse.

**Non-Goals:** database, instance, routing and DERP behavior (later changes); tenant upgrade, backup, suspend and delete; drift recovery; a self-service API.

## Decisions

1. **Nested module with `replace => ../` (2a).** Keeps the control plane out of the core module graph and build. Rejected: `go.work` (workspace files leak into upstream tooling and CI); a separate repository (loses in-repo `gen/client/v1`). Only `gen/client/v1` may be imported (constraint `controlplane-isolated-from-core`).
2. **Cluster-scoped Tenant, name is the identity.** The name feeds the namespace, Postgres identifier, hostname and MagicDNS domain, so a single validated string avoids mapping tables. Limit 40 characters: `tenant-` + 40 = 47 and `hs_` + 40 = 43, both well inside the 63-character Kubernetes and Postgres limits, leaving room for suffixed child names. Hyphen→underscore mapping cannot collide because underscores are not valid in DNS labels. Rejected: free-form display names with generated IDs (harder to audit, no readable hostnames).
3. **CEL validation in the CRD** for format, length and the reserved-name denylist. Admission rejects bad names before any side effect, so no webhook deployment is needed. Rejected: validating webhook (extra TLS and availability surface).
4. **Disjoint prefixes (8a), ConfigMap ledger with optimistic concurrency.** Each tenant gets IPv4 `/22` from `100.64.0.0/10` (about 4096 tenants × 1022 nodes) and IPv6 `/64` from `fd7a:115c:a1e0::/48`, the subset rule headscale enforces. Writes use the ConfigMap `resourceVersion`; on conflict the allocator re-reads and retries. An existing ledger entry for the tenant is reused, so restarts and re-reconciles are idempotent. The `/22` size is a constant that must not change after the first tenant exists. Rejected: overlapping defaults (makes IP-based isolation checks meaningless, assessment round 2 CRITICAL); a Lease-based lock (extra moving part for the same guarantee); deriving prefixes from a name hash (collisions).
5. **Deletion guard.** A finalizer is added on first reconcile. When `deletionTimestamp` is set, the operator leaves all resources in place and sets condition `Deleting=False` reason `DeletionNotSupported`. Rejected: allowing deletion (would orphan databases and keys with no defined cleanup).
6. **deploy/base with a default-deny NetworkPolicy template** applied to every tenant namespace; later changes add explicit allows.

## Task ownership and acceptance

| Task | Role | Accepted when (spec requirement) |
|---|---|---|
| 1.1 | controlplane-engineer | Control plane module boundary |
| 1.2 | controlplane-engineer | Tenant name validation; Reserved tenant names |
| 1.3 | controlplane-engineer | Disjoint per-tenant address allocation; Concurrent allocation safety; Allocation exhaustion (SC-8) |
| 1.4 | controlplane-engineer | Tenant namespace; Derived identifiers in status; Deletion is blocked |
| 1.5 | controlplane-engineer | Operator packaging; Default-deny tenant network policy |
| 1.6 | controlplane-engineer | Module-scoped verification |

No core-engineer task exists: decision 1a avoids the API-key seed hook. A core-engineer task may only be created by a later spec amendment, and is then limited to a small, upstream-friendly hook with tests.

## Risks / Trade-offs

- [Cluster-wide `pods/exec` (from 1a); RBAC cannot scope by namespace prefix] → Grant only `create` on `pods/exec` and `get` on pods; the threat model (task 6.3) must accept or mitigate it; option 1b (core seed hook) remains the documented alternative.
- [Ledger ConfigMap is a single hot object] → Tenant creation rate is low; conflicts are retried with bounded backoff; SC-8 exercises five concurrent creates.
- [Ledger loss or manual edit] → The allocator refuses to hand out a prefix already recorded in any Tenant status; manual edits are unsupported and documented.
- [Prefix size fixed after first tenant] → Constant documented in docs (change 7).
- [Finalizer leaves Tenants stuck in Terminating] → Intended; status reason and docs explain it.

## Migration Plan

Greenfield. Rollback is removing the operator Deployment; the CRD and existing Tenants remain (deletion is unsupported).
