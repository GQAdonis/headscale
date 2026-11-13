# Design: provision-tenant-headscale-instance

## Context

See proposal.md. Relevant upstream facts: `isSafeServerURL` (`hscontrol/types/config.go`) rejects a `server_url` host equal to, or a subdomain of, `dns.base_domain`; `<t>.know-me.tools` vs `<t>.ts.know-me.tools` satisfies it. Prefixes must be subsets of `100.64.0.0/10` and `fd7a:115c:a1e0::/48`. The admin API is HTTP `/api/v1` with Bearer API keys. The image is distroless and contains the `headscale` binary.

## Goals / Non-Goals

**Goals:** a converging, idempotent path from Tenant to a Ready instance with an admin key and a pre-auth key; state that survives pod restarts; tenant-attributable metrics.

**Non-Goals:** upgrades, backups, suspend, delete, API-key rotation schedule, drift recovery (V5), dashboards and alerts, OIDC beyond pass-through.

## Decisions

1. **Renderer in the control plane, not importing `hscontrol`.** The safety rule and prefix-subset rule are mirrored and covered by golden-file tests; importing `hscontrol/types` would break `controlplane-isolated-from-core`. Secrets go in through `HEADSCALE_DATABASE_POSTGRES_*` environment variables from the Secret, never into the ConfigMap.
2. **Deployment + PVC, replicas 1, Recreate.** Headscale is single-writer; Recreate avoids two pods sharing the noise key. The PVC holds `noise_private_key_path` so clients keep their sessions across restarts (SC-9). Rejected: StatefulSet (no benefit for one replica); emptyDir (loses noise key, forces re-registration).
3. **API-key bootstrap via exec (1a).** The operator execs `headscale apikeys create --expiration <configured>` in the running pod, captures stdout, and writes `headscale-admin`. On each reconcile it calls a cheap authenticated `/api/v1` endpoint; on 401 it re-mints. Captured output is never logged. Rejected: 1b, a core hook to seed a key from a file (would need upstream acceptance and a core-engineer task); an init container (it cannot reach the server's socket before the server starts).
4. **Tenant user and pre-auth key through `gen/client/v1`.** The operator lists users before creating (idempotent by name) and creates a pre-auth key only when the referenced Secret is absent, so restarts do not mint duplicates. The key is single-use; additional clients (e.g. the e2e harness's second client) get keys minted with the tenant's admin key. Status records Secret names only.
5. **Metrics (6a).** The Service exposes `metrics` on 9090 and carries `tenant=<name>`. The optional component adds a ServiceMonitor whose selector requires the `tenant` label key and relabels it into a `tenant` target label.
6. **Ready.** `Ready=True` requires DatabaseReady, the Deployment available, the admin key verified, and the user and pre-auth key Secret present. Routing and DERP add their own conditions in their changes.

## Task ownership and acceptance

| Task | Role | Accepted when (spec requirement) |
|---|---|---|
| 3.1 | controlplane-engineer | Rendered tenant configuration |
| 3.2 | controlplane-engineer | Tenant workload; Instance state survives restart (SC-9); Tenant instance network exposure |
| 3.3 | controlplane-engineer | Admin API key bootstrap |
| 3.4 | controlplane-engineer | Tenant user and pre-auth key; Tenant readiness (SC-1) |
| 3.5 | controlplane-engineer | Per-tenant metrics (SC-10) |
| 3.6 | controlplane-engineer | Idempotent reconcile; Secrets are never exposed |

No core-engineer task: decision 1a removes the need for a seed hook.

## Risks / Trade-offs

- [Cluster-wide `pods/exec`] → `create` only; exec targets only the pod selected by the tenant's labels in `tenant-<name>`; threat model 6.3.
- [CLI output format changes between headscale versions] → Image pinned by digest; parser tested against a recorded output; failure sets a clear condition.
- [API key expiry] → Expiration is an operator setting; re-mint on 401 recovers. Rotation schedule is deferred.
- [Single-use pre-auth key consumed or expired] → Operator decision 2026-11-11: a consumed key is kept (re-minting on every join would break idempotent reconcile); a key that expired unused is re-minted, so an unused valid key exists until the first client joins. Further keys are minted with the admin key (documented in change 7).
- [Headscale image] → Operator decision 2026-11-11: the HTTP /api/v1 that gen/client/v1 targets is unreleased (0.30.0 section of CHANGELOG.md; every published image up to 0.29.7 serves the gRPC-gateway REST API). The e2e harness builds the image from this tree and pins it by digest; `--headscale-image` must not default to a 0.29.x image. Production default is the 0.30.0 release once published.

## Migration Plan

Greenfield. Rollback: scale the operator down; tenant instances keep running.

## Open Questions

- Default pre-auth key and API key expiration values (operator-tunable; do not affect specs).
