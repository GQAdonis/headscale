# ASSESSMENT: tenant-lifecycle-hardening

Project: headscale (multi-tenant control plane, `controlplane/` module + `deploy/`)
Date: 2026-11-14
Codebase baseline: branch `mtcp/multi-tenant-control-plane` at `7f83cd05`. The previous phase closed PASS: 7 changes archived, e2e 19/19 PASS. The operator supports **create** only; tenants cannot be deleted, suspended or upgraded.
Cross-tool progress: none. `progress.json` shows 0/0 changes, and no other tool has written to this phase.

The goals are the five **proposals** G-01..G-05 in `goals.md`. None is adopted scope yet; the contract adoption at plan decides that.

## Recalled lessons that apply

- *"Preserve production evidence in dated review folders … never overwrite or mutate earlier evidence folders."* G-05 extends the e2e harness, which already writes `evidence/<UTC stamp>/`. New lifecycle and relay scenarios must keep that layout. They must not rewrite `multi-tenant-control-plane/evidence/20261113T080854Z`.
- *"Include plan amendments in reviewer and judge packets."* Last phase needed three signed amendments (ownerTask format, SEC checks, the SEC-2 oracle). Plan should name the scenarios and their oracles up front, and every amendment must be carried into the review packets.
- *"Installer behavior tests must exercise installer dispatch."* For lifecycle work: a unit test that a release function frees a `/22` is not evidence that deleting a Tenant frees it. The acceptance oracle has to go through `kubectl delete tenant` against the running operator.
- *"State build scope before reviewer handoff."* Last phase, two review slices fell back to harness-native (same model family) without that scope being stated up front. G-04 includes re-reviewing them.
- *"Avoid reentrant lock-taking CLIs and default fallbacks."* This applies to teardown. Release must take the same Postgres advisory lock and the same IPAM ledger ConfigMap that create uses, without nesting, and must not hide a failed release behind a default.

Recurring pattern from the previous reflection, which shapes the risk notes below: **admission/CEL correctness and concurrency defects survived three review rounds and were found only by execution.** Delete and suspend add new state transitions in both of those areas.

## Knowledge gaps (from prior-context.md)

These are listed as `prior-context.md` gives them. They are the previous phase's technical debt, recorded as knowledge gaps:

- Final-review WARNINGs, logged and not fixed (6 named items plus per-slice WARNINGs; 21 WARNINGs in `review/final/*/findings.json`)
- No derper-level flood limiting
- Derper availability: single replica, certificate loaded once, node key regenerated on restart
- Concurrent `REVOKE … FROM PUBLIC` XX000 contention
- Gateway API discovered once at operator start
- `controlplane/ci/controlplane.yml` not wired in

Optional, not run: `/learn-goal derper-mesh-ha` and `/learn-goal cert-manager-dns01-provider` would cover the two areas where this phase depends on behaviour outside this repository.

## IMPLEMENTATION STATUS

### G-01 Tenant lifecycle beyond create

**Delete: MISSING (deliberately blocked).**
- `reconcileDelete` (`controlplane/internal/controller/tenant_controller.go:300-313`) only sets `Deleting=False/DeletionNotSupported`. The finalizer `tenancy.know-me.tools/deletion-guard` is never removed.
- **IPAM:** every tenant holds **two** prefixes: an IPv4 `/22` from `100.64.0.0/10` and an IPv6 `/64` from `fd7a:115c:a1e0::/48` (`DefaultPool`, `internal/ipam/pool.go:128-140`), stored together as one `Allocation` (`ledger.go`, `Allocation.prefixes()`). `internal/ipam/allocator.go` has `Allocate`/`tryAllocate`/`choose` only. There is **no release path for either family**. A release needs a new CAS write on the ledger ConfigMap that removes both prefixes atomically. Quarantine, if adopted, must cover both families: a recycled `/64` has the same stale-peer risk as a recycled `/22`.
- **Postgres:** `pgprovision.Provisioner` exposes only `Ensure` (`provisioner.go:119`). There is no DROP for the database or role. The ownership stamps (`COMMENT ON DATABASE/ROLE` carrying the Tenant UID, `ownership.go`) already exist and are the natural guard for a safe drop.
- **Namespace:** everything else (Deployment, PVC `headscale-data`, Secrets, NetworkPolicies, HTTPRoute) lives in `tenant-<name>`. Removing the namespace cascades, but namespace deletion is asynchronous, and the HTTPRoute and ReferenceGrant layout must be checked.
- **Docs:** the manual deletion runbook is in `docs/multi-tenancy/tenants.md#delete-a-tenant`.
- **Retention:** there is no retention or backup concept. The docs say *"backup and restore: not supported"* (`limitations.md:14`).

**Suspend / resume: MISSING.**
- `TenantSpec` is an empty struct (`api/v1alpha1/tenant_types.go:155`), so there is no field to express intent.
- The operator converges the Deployment and would revert a hand scale-down (`limitations.md:15`).
- `/verify` fan-out would need to treat a suspended tenant's nodes as deny; today an unreachable tenant just fails closed per key.

**Upgrade: MISSING.**
- The headscale image is one operator-wide flag, `--headscale-image`, required and digest-pinned (`cmd/operator/main.go:168-170, 257-262`). There is no per-tenant version.
- There is no ordering or canary, and no rollback.
- The instance uses the `Recreate` strategy with one replica, so every image change is an outage for that tenant.
- Headscale DB migrations run at instance start and are forward-only (AGENTS.md "Database Migration Rules"), so **rollback after a migrating upgrade is unsafe without a backup**. This couples upgrade to backup, which the goals do not mention.

### G-02 Shared relay hardening

**HA: MISSING.**
- `deploy/components/derper/deployment.yaml:30` has `replicas: 1`.
- The node key is `-c=/var/lib/derper/derper.key` on an `emptyDir`, so it is regenerated on every restart.
- The pinned derper (`tailscale.com v1.105.0-pre…f7c1b8e52600`) **does** support meshing (`-mesh-with`, `-mesh-psk-file`; `cmd/derper/derper.go:75-76`, `mesh.go:26`). HA is therefore configuration plus a mesh PSK Secret plus stable per-replica identity (StatefulSet or per-replica key Secrets), not upstream work.
- UNKNOWN: whether the Service and the DERP map can present several mesh members as one region with the current single-hostname `derp.know-me.tools` certificate and the SNI check.

**Certificate reload: MISSING.** `NewManualCertManager` calls `tls.LoadX509KeyPair` once at construction (`cmd/derper/cert.go:117-121`). cert-manager renewal takes effect only after a pod restart. The options are a restart-on-Secret-change mechanism, a sidecar or reloader, or a derper patch.

**Flood limiting: MISSING at the derper.**
- `-accept-connection-limit/-burst` exist (`derper.go:90-91`), but the rate-limited listener's error ends `Serve` and derper exits via `log.Fatal`, as observed at the boundary (SEC-6 FAIL, removed in `5a7edb77`).
- The latest upstream release is `tailscale.com v1.104.7` (2026-11-12). It is **older** than the pinned pseudo-version, so no released fix is available. UNKNOWN: whether tailscale `main` has fixed it.
- The current bounds are the operator's `/verify` per-source limiter and fan-out caps (`internal/verify/limiter.go`, `fanout.go`).

### G-03 Production DNS-01: STUB

- `deploy/components/gateway-issuer-prod/clusterissuer.yaml` has `dns01: {}`, a deliberate placeholder that cert-manager rejects. It is labelled UNVALIDATED.
- No DNS provider is named, and none has credentials.
- Validating this needs real control of `know-me.tools` DNS and a provider credential that the operator creates out of band. The agent cannot supply either (security constraint: never collect API keys).

### G-04 Close logged debt: PARTIAL (inventory exists, nothing closed)

The full itemized inventory is in `debt-inventory.md`, next to this file. It has 21 final-review WARNINGs (W-01..W-21, each with slice, file:line, claim and proposed verification) and 9 other items (D-01..D-09, each with location, required outcome and verification). Summary:

- **Final-review WARNINGs:** 21 across 10 slices.
  - Per-slice counts: cmd 4, workload-hsconfig 3, controller-a 3, controller-b 2, pgprovision 2, verify 2, fixes 2, api-exec 1, deploy-base 1, deploy-components 1.
  - 6 are named in the reflection, for example `--api-key-expiration` accepting `0d` (`cmd/operator/main.go:347`) and IPAM backoff ignoring ctx (`internal/ipam/allocator.go:126`).
  - All CRITICALs were fixed in `fcbe64f6`.
- **CI:** `controlplane/ci/controlplane.yml` exists, but `.github/workflows/` has no controlplane workflow. The upstream workflows run `./...` from the root, which skips the nested module.
- **Vendor hash:** `flakehashes.json`/`flake.nix` do not cover `controlplane/go.mod`, so `nix build` of the operator is undefined.
- **REVOKE contention:** retried, not serialized.
- **Gateway API discovery:** happens once at operator start.
- **QA:** `refine-validate` ran on 0 of 7 changes.
- **Review gap:** 2 review slices (`cmd`, `workload-hsconfig`) were reviewed harness-native, not cross-model.
- **KBD:** a phantom row makes `reconcile` exit 2.

### G-05 Extended boundary e2e: MISSING (harness exists)

**Current scenario inventory and baseline.** The official run `multi-tenant-control-plane/evidence/20261113T080854Z/e2e.json` reports overall `PASS` with every scenario `PASS`:
- SC-1..SC-11: all PASS.
- SEC-1..SEC-8: all PASS.
- **SEC-6 disposition:** SEC-6 FAILed in an earlier attempt because the derper `-accept-connection-*` flags crashed the relay. It PASSed in the official run after `5a7edb77` removed those flags. In that run, SEC-6 proves that the operator's `/verify` limiter bounds the flood and the relay survives. It does **not** prove flood limiting at the derper's accept loop. G-02 must either add that and extend SEC-6, or keep the operator-only bound explicitly.

Neither SC-x nor SEC-x covers lifecycle or relay HA, reload or renewal.

Harness details:

- `controlplane/hack/e2e/` (`run.sh`, `lib/{bringup,scenarios,security,common}.sh`, `assert/`) runs SC-1..11 and SEC-1..8 on k3d 5.9.0 / k3s 1.35 on OrbStack.
- There are no lifecycle or relay scenarios.
- SEC-7 restore and cleanup currently leave Tenants in place because deletion is blocked (the re-review NB2 fix). Deletion support **changes the harness's own teardown**. Its cleanup assumptions must be revisited, or the harness will start deleting data it previously kept.

## CROSS-TOOL PROGRESS

NONE: no cross-tool activity recorded. The previous phase's voided phantom change row is still present in canonical state, outside this phase.

## SPEC GAP SUMMARY

The current specs (`openspec/specs/`) are `operator-docs`, `shared-derp`, `tenant-database`, `tenant-instance`, `tenant-isolation-acceptance`, `tenant-model` and `tenant-routing`.

- **tenant-model:** it specifies that deletion is unsupported and the finalizer holds the Tenant. G-01 is a **behaviour reversal** of an existing requirement, so it needs a MODIFIED delta, not just an ADDED one.
- **tenant-database:** there is no requirement for teardown, retention or drop.
- **tenant-instance:** it has no requirement for suspend, version selection or upgrade ordering.
- **shared-derp:** "Shared derper deployment" sets no replica count; the single replica lives only in the manifest. There is no requirement for HA, certificate reload or flood bounds at the relay itself (only the `/verify` "Bounded and observable fan-out").
- **tenant-routing:** it covers the dev CA, and prod DNS-01 is explicitly a template. G-03 needs a MODIFIED requirement if a provider is adopted. Delete also needs the route removed with the namespace.
- **tenant-isolation-acceptance:** needs a MODIFIED delta. It names SC-1..11 and SEC-1..8 and the evidence layout; the teardown and SEC-7 restore requirements assume deletion is blocked (re-review NB2). The delta must add the adopted lifecycle and relay scenarios, change teardown to tolerate (or use) real deletion, and keep the rule that the final evidence run covers every scenario.
- **operator-docs:** needs a MODIFIED delta. It requires the docs to describe delivered behaviour, and `docs/multi-tenancy/limitations.md` and `tenants.md#delete-a-tenant` currently document deletion, suspend and upgrade as unsupported. Every adopted lifecycle or relay operation needs a runbook page change and an update to the limitations table and accepted-risk list (A4 revocation bound, A10 shared certificate).
- **No spec at all** for backup/restore, which upgrade depends on (see G-01).

## BUILD HEALTH

- **Build check:** PASS. `cd controlplane && go build ./... && go vet ./...` returned exit 0 on 2026-11-14, using Go 1.27.4.
- **Tests:** UNKNOWN for today. They were last run at the boundary (envtest + unit PASS, e2e 19/19 PASS, `evidence/20261113T080854Z`) and not re-run in this read-only assessment.
- **Known violations:** none at the constraint gate.
- **Root module:** `TestAPIv2/TSCLI` is BLOCKED because `tscli` is absent from the environment.
- **Test coverage:** PARTIAL. Controller, IPAM, pgprovision and verify have unit/envtest coverage, but no tests exist for the absent lifecycle paths.

## CONSTRAINT CHECK

- **AGENTS.md violations:** NONE. `git diff main...HEAD -- hscontrol cmd go.mod go.sum` is empty, so there are no core changes.
- **Risk to an AGENTS.md rule:** any derper fix done by *patching* tailscale must not touch the root `go.mod`, because of the gvisor/tailscale pinning rule. A patched derper belongs in `controlplane/hack/derper` or a separate module.
- **constraints.md violations:** NONE known.
- **Policy note:** `.github/workflows` wiring touches upstream CI. G-04 says it is kept out of upstream PRs, which needs a mechanism, such as a separate workflow file excluded from upstream PR commits. This is the operator's call.

## GOAL PROGRESS

| Goal | Status | Reason |
| --- | --- | --- |
| G-01 lifecycle | NOT MET | Delete is blocked by design; suspend and upgrade are absent; IPAM and pgprovision have no release primitives. |
| G-02 relay | NOT MET | 1 replica, emptyDir node key, cert loaded once, accept-limit crashes. Mesh support exists upstream. |
| G-03 DNS-01 | NOT MET | Template only; no provider, no credential. Needs operator-owned DNS access. |
| G-04 debt | NOT MET | 21 WARNINGs open; CI, vendor hash, REVOKE, Gateway discovery, QA and the 2-slice re-review all open. |
| G-05 e2e | NOT MET | The harness exists; it has no lifecycle or relay scenarios, and its teardown assumes deletion is blocked. |

## Risks and concerns

1. **Scope size.** The phase bundles five goals, each comparable to a previous-phase change or two. Last phase, 7 changes produced a boundary that needed 3 e2e attempts and 16+ harness or product faults. Plan should consider splitting, for example lifecycle (G-01 + its e2e) first and relay/TLS/debt second, or ordering by risk.
2. **Delete is destructive and irreversible.** It drops a Postgres database, frees a prefix that may be reused by a new tenant, and deletes the noise-key PVC.
   - **Prefix reuse:** without a quarantine period, a recycled `/22` or `/64` could let a new tenant's nodes receive the IPv4 or IPv6 addresses of a deleted tenant's still-cached peers.
   - **Retention:** the retention policy (immediate vs grace period vs archive-then-drop) is an operator decision. It is a safety requirement, not an implementation detail.
3. **Upgrade without backup is one-way.** Headscale migrations are forward-only. Either backup is in scope with upgrade, or upgrade is limited to "roll forward only, documented".
4. **G-03 cannot be completed by the agent alone.** It needs the operator's DNS provider and credential. If those are not available this phase, G-03 should be explicitly excluded rather than left as a PARTIAL.
5. **Upstream-fix dependency (G-02 flood).** No released tailscale fixes the accept-limit crash. A front proxy (Envoy TCP rate limit) or a patched derper are the in-repo options. Each adds a component that the threat model must cover.
6. **Harness teardown inversion (G-05).** Enabling deletion changes what the harness's cleanup and SEC-7 restore do, and the previous phase broke on exactly this (NB2).

## Value scenario discovery (proposals — not adopted)

This is a bounded candidate frontier for the plan to adopt or reject. Each line gives actor → outcome; source; why now; likelihood.

| ID | Scenario | Source | Why now | Likelihood |
| --- | --- | --- | --- | --- |
| V-1 | Admin deletes Tenant X → X's namespace, DB, role and **both** prefixes (`/22` and `/64`) are released after the retention rule; Tenant Y keeps working; a new tenant never receives either of X's prefixes during quarantine | G-01, limitations.md | Deleted tenants currently leak every resource | High |
| V-2 | Admin suspends X → X's clients lose the control plane and the relay (`/verify` denies X keys), Y unaffected; resume restores X with the same keys and nodes | G-01 | No stop switch exists | Medium |
| V-3 | Admin changes X's headscale version → only X restarts, migrations run, nodes reconnect; Y keeps its version | G-01 | Image is operator-wide today | Medium |
| V-4 | Derper pod restart or roll → relayed traffic recovers via the second mesh member without a client-visible outage | G-02 | Single replica, emptyDir key | High |
| V-5 | cert-manager renews derp-tls → derper serves the new cert without manual restart | G-02 | Renewal currently needs a restart | Certain (every 60–90 days) |
| V-6 | Connection flood against derper → derper stays up; legitimate clients still connect | G-02, SEC-6 history | Flags crash the relay | Medium |
| V-7 | Production wildcard cert issued via DNS-01 with a named provider | G-03 | Template unvalidated | UNKNOWN (depends on operator DNS) |
| V-R1 (rare-critical) | Delete requested while the instance or Postgres is unreachable → nothing partially dropped; deletion retries; neither the `/22` nor the `/64` is freed before the DB/role drop is confirmed | Risk 2 | Ordering bugs cause irreversible loss | Low but critical |
| V-R2 (rare-critical) | Two operator replicas process the same delete → exactly one release; ledger CAS conflict handled | Recurring concurrency class | Two operator replicas are the default | Low but critical |

Deferred candidates are self-service API, backup/restore as a product feature, and multi-cluster. They stay excluded unless adopted.

## Adopted-outcome contract inputs (to be decided by the operator at plan)

No adoption has been recorded for this phase. These are the open decisions:

| Input | Current state |
| --- | --- |
| User operation | Proposed: "an administrator can delete, suspend/resume and upgrade a tenant through the Tenant object, and the shared relay survives restarts, renewals and floods." OPEN: adopt, narrow, or split. |
| Observed baseline | As above. UNKNOWNs: tailscale `main` accept-limit fix status; mesh behaviour behind one Service/SNI; operator DNS provider. |
| Desired observable result | One final evidence run (new dated directory, not overwriting `multi-tenant-control-plane/evidence/20261113T080854Z`) in which **every** existing scenario, SC-1..SC-11 and SEC-1..SEC-8 (19), **and** every adopted lifecycle and relay scenario reports PASS, as G-05 requires. A per-scenario run alone is not sufficient. |
| Supported environments | Previous phase: k3s 1.35 / k3d 5.9.0 / OrbStack, cert-manager v1.21.3, Envoy Gateway v1.9.3. OPEN: unchanged? |
| Required safety checks | Proposed: V-R1, V-R2; prefix quarantine; no cross-tenant effect from lifecycle ops; the 19 existing scenarios still PASS in the same final run. |
| Exclusions | Proposed: self-service API, multi-cluster. OPEN: backup/restore; G-03 if no DNS provider is available. |
| Risk acceptance | OPEN: retention policy for deleted data; roll-forward-only upgrade. |
| Decision owner | The operator (repository owner), as for the previous phase. |

### Questions for plan

1. **Scope.** (a) All of G-01..G-05 in one phase; (b) lifecycle (G-01 + G-05 lifecycle scenarios + G-04 debt) now, with relay/TLS next phase; (c) relay/TLS/debt now, lifecycle next; (d) other.
2. **Delete retention.** (a) Immediate drop on delete; (b) grace period (e.g. 7 days), then drop; (c) keep the namespace, PVC, Secrets and DB, scale compute to 0 and remove the route, with an explicit later purge (deleting the namespace would delete the PVC, so the namespace must stay); (d) snapshot the PVC (VolumeSnapshot or `Retain` reclaim policy) and dump the DB before deleting the namespace, with defined restore and purge steps; (e) other.
3. **Prefix reuse (IPv4 `/22` and IPv6 `/64` alike).** (a) Quarantine both freed prefixes for N days; (b) never reuse; (c) reuse immediately; (d) other.
4. **Suspend semantics.** (a) Scale to 0 and deny `/verify`; (b) scale to 0 only; (c) not this phase.
5. **Upgrade.** (a) Per-tenant image field, roll forward only, documented; (b) per-tenant image plus backup before upgrade; (c) operator-wide image with ordered tenant rollout; (d) not this phase.
6. **Derper HA.** (a) StatefulSet of 2+ meshed replicas with stable keys; (b) single replica with stable key + PDB only; (c) not this phase.
7. **Flood limiting.** (a) Envoy/TCP front proxy; (b) patched derper build in `controlplane/hack/derper`; (c) upstream PR and wait; (d) accept the operator-side `/verify` bounds only.
8. **DNS-01.** (a) The operator names a provider and supplies a credential out of band this phase; (b) exclude G-03.
9. **CI.** (a) Add a separate `controlplane` workflow file on this branch, excluded from upstream PRs; (b) keep it in `controlplane/ci/` only; (c) other.

## Adversarial review

Judge: Moonshot `k3.1-pro-highspeed` through the liter-llm gateway, artifact mode. The producer is `claude-opus-5-5`. The tooling records `cross_model_check: unverified-producer-unknown` because the producer has no canonical identity tuple in `models.toml`; the two models are in fact different.

- **Round 1: BLOCK, 3 CRITICAL and 2 WARNING. All five were accepted and fixed** (`review/assess/findings.round1.json`, pre-fix text in `review/assess/assessment.round1.md`):
  - The IPv6 `/64` lifecycle was omitted. It is now covered throughout.
  - Retention option (c) kept a PVC while deleting its namespace. Rewritten, and option (d), snapshot/dump, added.
  - The G-05 "all scenarios PASS" requirement and the SEC-6 baseline were unclear. Explicit 19/19 inventory and SEC-6 disposition added.
  - WARNING: G-04 was not itemized. `debt-inventory.md` added.
  - WARNING: the `operator-docs` and `tenant-isolation-acceptance` spec gaps were unassessed. Both added.
- **Round 2: PASS, 0 findings** (`review/assess/findings.json`). The anti-theater gate passed (score 0.0).
  - Caveat: the round-2 packet included my summary of the fixes as feedback, which can anchor the judge.
  - `debt-inventory.md` was not in the packet, so its content is unreviewed.

## Sycophancy Review

`detect_sycophancy` (standard), run on the goal-progress, build-health, risk and spec-gap sections: score 0.0, no patterns (`sycophancy/assess-20261114T101133Z.json`).

ASSESSMENT COMPLETE
