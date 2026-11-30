# Design: harden-operator-correctness

## Context

See proposal.md. The items come from `.kbd-orchestrator/phases/tenant-lifecycle-hardening/debt-inventory.md`, which gives each one's file and line. All of them are in the `controlplane/` module, `deploy/` or the new workflow file. None needs a headscale core change.

## Goals / Non-Goals

**Goals:**
- Close every W-xx and D-01..D-04 item assigned to this change, each with a test or render check that fails on the pre-fix behavior.
- Make the provisioner's locking safe to reuse for the database drop (change 3).

**Non-Goals:**
- Lifecycle behavior (changes 2–5).
- Relay HA or flood limiting at the derper (G-02).
- A nix package for the operator (D-04 is closed by a documented decision only).

## Decisions

1. **Bounded lock wait (W-13).** Before taking the advisory lock, the provisioner runs `SET lock_timeout` on its session. The value is the time left on the reconcile context's deadline. If the context has no deadline, a provisioner default bound is used instead. A timeout returns the existing lock-busy error, which is reported as `DatabaseReady=False` and requeued. It never blocks indefinitely, and it is never treated as success. The lock is taken once per operation and is never nested. `Drop` (change 3, task 3.2) uses the same lock with the same bound.
2. **Serialized PUBLIC revoke (D-01).** `REVOKE CONNECT … FROM PUBLIC` runs while the advisory lock is held. As defense in depth, SQLSTATE XX000 ("tuple concurrently updated") is retried a bounded number of times, and each retry is logged. When retries run out, the error is surfaced. Rejected alternative: retry without serializing, which is today's behavior and keeps the contention.
3. **CONNECT-grant reconciliation (W-15).** On each `Ensure`, the provisioner reads the database ACL and revokes `CONNECT` from every explicit grantee other than the owning role and the admin role. A role from another tenant that was granted CONNECT out of band loses it on the next reconcile.
4. **Rollback on a detached context (W-16).** The rollback path uses a context detached from the cancelled reconcile context, with its own short timeout, so it cannot block indefinitely.
5. **Late Gateway API discovery (D-02, DB-2).** The route stage re-checks whether the Gateway API is available on each reconcile in which it is absent, by resetting the discovery or RESTMapper cache. It does not rely on a flag set once at start. While the API is absent, the stage reports `RouteReady=False/GatewayAPIUnavailable` and requeues. Once the CRDs exist, the stage converges without a manager restart. A test hook that disables re-discovery provides DB-2's negative control.
6. **Drift predicate (W-09).** The route comparison looks only at fields the operator sets. Fields the API server defaults (for example backendRef `group`, `kind` and `weight`, and the default path match) are normalized before the comparison, so a defaulted object never triggers an update. The test feeds a server-defaulted object and asserts that no Update call is made.
7. **Fan-out accounting (W-17).** The per-tenant call counter is incremented when a call is dispatched, not when its result is collected. A decision that returns early (first admit) still counts every call it started, including calls later cancelled.
8. **ServiceMonitor relabel (W-12, DB-1).** The final relabel rule states `regex: ^$` explicitly on the tenant label, with `action: drop`. `controlplane/hack/check_monitoring_render.sh` renders `deploy/overlays/dev-monitoring` and asserts the rule. It must also fail on `controlplane/hack/fixtures/servicemonitor-prefix.yaml` (regex omitted), which is DB-1's negative control.
9. **Admin key recovery (W-06, W-07).**
   - **Write failure:** if the Secret write fails after a successful mint, the operator expires the newly minted key (by its non-secret prefix) before the reconcile returns.
   - **Expiry failure:** if expiry also fails, the prefix (never the key) is recorded on the namespace, and the next reconcile expires that key first.
   - **Message stability:** the AdminKeyReady message is derived from state that does not change between reconciles, so a successful replacement does not cause repeated status rewrites.
10. **Startup validation:**
    - **W-04:** `--api-key-expiration` must parse to a value greater than 0. `0d` and `0s` refuse startup.
    - **W-20:** base domains must be non-empty, lowercase and without a trailing dot.
    - **W-21:** `workload.Validate` rejects empty PodLabels for gateway and operator peers, and rejects tenant-prefixed peer namespaces.
    - **W-19:** the derpcheck tells a missing `derp.urls` key apart from an empty list.
11. **Cache and runnable placement (W-02, W-03).**
    - **Cache:** Secrets and ConfigMaps read through the cached client are restricted by namespace or label, so the operator never opens cluster-wide Secret informers.
    - **`/verify`:** the Runnable reports `NeedLeaderElection() == false`, so it serves on both replicas.
    - **Readiness:** the readyz check covers the `/verify` listener.
12. **CI (D-03, DB-3).** A separate workflow file, `.github/workflows/controlplane.yml`:
    - It is path-filtered to `controlplane/**` and `deploy/**`, plus the workflow file itself.
    - It runs inside `controlplane/`: build, vet, test (including race), and `golangci-lint`.
    - It runs the `kustomize build` loop over `deploy/base` and `deploy/overlays/*`.
    - It is kept out of upstream PR commits (operator decision 6).
    - DB-3 is checked with `actionlint`, plus a broken-`on:` fixture as the negative control.
13. **Tooling details:**
    - **W-05:** `verify-generated` checks `git status --porcelain` including untracked files.
    - **W-11:** the README runbook derives the role name with hyphens mapped to underscores.
    - **D-04:** a note in `controlplane/README` or `deploy/base/README.md` records that the operator is built only by its Dockerfile, with no flake package and no vendor hash.

**Ordering.** 1.2 lands before change 3 starts, because `Drop` reuses its lock. 1.1 lands before change 2, because both edit `cmd/operator/main.go`. 1.4 adds tests for code that 1.1–1.3 do not otherwise cover. Each fix in 1.1–1.3 ships with its own failing-first test.

## Task ownership and acceptance

| Task | Role | Accepted when |
|---|---|---|
| 1.1 | controlplane-engineer | tenant-routing "Late Gateway API discovery" (DB-2 oracle and control) and "Server-defaulted route fields are not drift"; tenant-instance "Admin API key expiration is positive" and "Admin key write failure recovery"; W-02/W-03 tests pass |
| 1.2 | controlplane-engineer | tenant-database "Bounded provisioning lock wait", "Serialized PUBLIC revoke", MODIFIED "Connect restricted to the owning role"; W-16 test passes |
| 1.3 | controlplane-engineer | shared-derp MODIFIED "Bounded and observable fan-out"; DB-1 render check passes and fails on the fixture; W-19/W-20/W-21 tests pass |
| 1.4 | controlplane-engineer | Regression tests for W-01, W-08, W-10/W-14 and W-18 exist and pass, and each one fails when the behavior it pins is reverted |
| 1.5 | controlplane-engineer | DB-3 (actionlint passes on the workflow and fails on the fixture); W-05 fails on an untracked generated file; W-11 runbook corrected; D-04 note present |

There is no core-engineer task.

## Risks / Trade-offs

- [The lock timeout is too short under load] → It comes from the reconcile deadline, and a timeout requeues rather than failing permanently.
- [Re-discovery adds API calls] → It runs only while the Gateway API is absent, and stops once the API is found.
- [The CI file reaches an upstream PR by accident] → It is a separate file, excluded when preparing upstream PRs, as recorded in the plan.

## Migration Plan

All changes are behavior fixes. Existing Tenants converge unchanged. A tenant database that holds an explicit cross-tenant CONNECT grant loses it on the first reconcile, which is the intended correction. Rollback means reverting the commits; there is no data migration.
