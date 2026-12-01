PLAN: tenant-lifecycle-hardening
Project: headscale (multi-tenant control plane)
Date: 2026-11-14
OpenSpec available: YES (managed runner, OpenSpec 2.0.0, refreshed 2026-11-14)
Changes to implement: 7 (19 tasks)
Method: VLBV (operator decision 2026-11-14). All agreed production work, including the unit and envtest code each task names, is written first. Then one boundary run, under a signed contract.

## Operator decisions (2026-11-14, Travis James)

| # | Question | Decision |
| --- | --- | --- |
| 1 | Scope | **Lifecycle + debt now.** Lifecycle is G-01, plus the G-05 scenarios for lifecycle and G-04. Relay hardening (G-02) and production DNS-01 (G-03) are excluded and go to the next phase. |
| 2 | Delete retention | **Grace period, then drop.** On delete, the operator scales to 0 and removes the route. The namespace, PVC, Secrets and DB are kept for `--deletion-grace-period` (default `168h`). Then it drops everything and releases the prefixes. |
| 3 | Prefix reuse | **Quarantine.** The IPv4 `/22` and IPv6 `/64` are both held as quarantined for `--prefix-quarantine` (default `720h`), then become reusable. |
| 4 | Suspend | **Scale to 0 + deny relay.** `spec.suspend: true` scales headscale to 0, and `/verify` denies that tenant's nodes. Resume keeps the same keys and nodes. |
| 5 | Upgrade | **Per-tenant image, roll forward.** An optional, digest-pinned `spec.headscaleImage` overrides `--headscale-image`. Only that tenant restarts. Rollback after migrations is documented as unsupported. |
| 6 | CI | **Separate workflow file**, `.github/workflows/controlplane.yml`, path-filtered to `controlplane/**` and `deploy/**`. It is kept out of upstream PRs. |
| 7 | Vendor hash (D-04) | **Dockerfile only.** The decision is documented; there is no flake change. |
| 8 | Method | **VLBV**, as in the previous phase. |

The default values for the grace period (`168h`) and quarantine (`720h`) are the ones offered in the decision options. Both are operator flags, and the e2e harness sets them short.

## Prior context cited

- **"Require spec deltas before accepting /kbd-plan OpenSpec changes."** Every change below names its spec capabilities and must ship `specs/<capability>/spec.md`, and `openspec validate --strict` gates emission. G-01 *reverses* an existing requirement (tenant-model "deletion unsupported"), so that delta is MODIFIED, not ADDED.
- **"Include plan amendments in reviewer and judge packets."** Amendments are merged into this file. Last phase needed three signed amendments, so the oracles below are written out in full now.
- **"Installer behavior tests must exercise installer dispatch."** Lifecycle oracles go through `kubectl delete tenant` / `kubectl patch tenant` against the running operator, not through unit calls. Unit and envtest tests are supporting evidence only.
- **"Avoid reentrant lock-taking CLIs and default fallbacks."** Drop takes the same Postgres advisory lock as create, once, with a bounded `lock_timeout` (W-13). A failed release keeps the finalizer and reports `PurgeFailed`. It never falls back to "released".
- **"Preserve production evidence in dated review folders."** The boundary run writes `evidence/<UTC stamp>/` under *this* phase and never touches `multi-tenant-control-plane/evidence/20261113T080854Z`.
- **Previous reflection:** admission/CEL and concurrency defects survived three review rounds. That is why there are dedicated scenarios for the rare-critical cases: LC-6 (purge while Postgres is unreachable), LC-7 (leader loss mid-purge) and SEC-9 (namespace delete confinement). The security review (6.3) runs only on the complete implementation.

## Scope cuts and trade-offs

**Excluded, and why:**
- **Relay hardening (G-02):** derper HA, certificate reload and flood limiting at the accept loop.
- **Production DNS-01 (G-03).**
- **Backup/restore** as a product feature.
- **Self-service API** and **multi-cluster.**
- **Upgrade rollback:** forward-only migrations make it unsafe without backups.
- **Immediate purge before the grace period ends:** not requested. Deleting the Tenant's finalizer by hand remains the documented emergency path, with its consequences.

**Accepted consequences:**
- **Deleted tenant's relay sessions:** existing DERP sessions survive until they reconnect. This is accepted risk A4, unchanged; `/verify` denies new admissions from the moment of delete.
- **Suspended tenant:** its clients lose the control plane and new relay admissions. Established peer-to-peer WireGuard paths between its own nodes may persist until key expiry or netmap staleness, as in upstream headscale downtime.

**Debt dispositions:**
- **D-04:** closed as a documented decision only.
- **D-07** (`tscli`): **no waiver.** `tests-pass` (`go test ./...`) is a blocking constraint, and `TestAPIv2` requires `tscli` (`hscontrol/servertest/apiv2_devices_test.go:242`, provided by nixpkgs through `flake.nix`). Neither `tscli` nor `nix` is installed on this machine. Installing `tscli` is a **boundary prerequisite** and a machine-level change that needs operator authorization at execute. Two routes: install nix and use `nix develop`, or `go install` the tscli release pinned by this repo's `flake.lock` nixpkgs. Until `tests-pass` passes, the boundary is BLOCKED and the phase cannot close.
- **D-05** (`refine-validate`): **in scope.** `/refine-validate <change-id>` runs for each of the 7 changes at the final QA gate, after the complete implementation and the boundary run, per the KBD execute protocol (QA is not run per task). The receipt is `.refiner/artifacts/<change-id>/refinement_log.md`. A FAIL is fixed, and the fix triggers the re-run rule below.
- **D-08** (KBD phantom row) and **D-09** (review tooling config): operator tooling, out of product scope. They are listed so they are not lost.

**Pool math:** `--prefix-quarantine` shrinks the effective pool by the number of tenants deleted in the last 720h. With roughly 4000 slots this is acceptable, and the docs state the arithmetic.

## Contract amendment 1 (2026-11-14, pending operator signature)

The threat model (§8), security review (`review-lifecycle.md`) and re-review (`rereview-lifecycle.md`) added scenarios LC-8, LC-9 and SEC-10..SEC-15, and strengthened the LC-1 (L6 `rolcanlogin`), LC-6 (step-1 failure) and SEC-9 (policy and binding shape) oracles. The scenario table below is the amended one, and `adopted-contract.json` carries the same text. The product and harness scope added for them is in commits 52097199, c3b08909 and 610f05c7.

## Contract amendment 2 (2026-11-14, boundary)

The first boundary e2e run (evidence/20261114T155127Z) FAILed SEC-9. Deleting `default` as the operator was refused by Kubernetes' NamespaceLifecycle protection ("this namespace may not be deleted") before admission ran, so the oracle's "refused by tenant-namespace-identity" could never hold for `default`. The policy refused `tenant-fake` as required, and the `tenant-alpha` control passed. This is an oracle fault, not a product defect. The amended SEC-9 oracle requires `default` to be refused by any component (recorded), and proves the policy on a non-tenant namespace `sec9-plain` plus `tenant-fake`.

## Contract amendment 3 (2026-11-14, boundary)

Boundary e2e run 2 (evidence/20261114T165855Z) passed 34 of 36 scenarios. LC-1 and LC-4 were INCONCLUSIVE because the derper keeps a single connection to `/verify`, so priming reached only one of the two operator replicas. In both scenarios the replica that answered after the transition was the primed one, and it denied with the correct reason (`tenant_deleting` / `tenant_suspended`). The amended oracle keeps the full check when every replica is primed; otherwise it requires every replica that denies after the transition to have been primed and to deny with the attributed reason. That is exactly the condition under which attribution is sound.

## Adversarial review

**Round 1: BLOCK, 3 CRITICAL and 3 WARNING.** Judge Moonshot `k3.1-pro-highspeed` via liter-llm. Findings: `review/plan/findings.round1.json`; pre-fix text: `review/plan/plan.round1.md`. All six were accepted and fixed:
- **D-05:** `refine-validate` is now scheduled at the final gate.
- **Docs:** they were scheduled before the evidence they cite. Split into 7.1 (pre-boundary draft) and 7.2 (post-boundary).
- **D-07:** the waiver on a blocking test is removed; installing `tscli` is now a boundary prerequisite.
- **2.2:** the quarantine-0 contradiction is resolved.
- **Stale evidence:** a re-run rule was added.
- **Contract-adopt:** the script path is stated.

**Round 2: BLOCK, 2 CRITICAL, 6 WARNING and 1 SUGGESTION.** Kimi timed out twice (524), and MiniMax-M3 returned unusable output, so this round ran as a fresh-context **harness-native** subagent: same model family, isolation weaker, recorded as such. Findings: `review/plan/findings.json`; pre-fix text: `review/plan/plan.round2.md`. All nine were accepted and fixed in this revision:
- **CRITICAL, foreign-owned objects:** the purge had no outcome for a database or role owned by someone else. Now they are skipped as not owned, the purge continues, and SEC-7's `sec7f` deletes cleanly while its foreign database survives.
- **CRITICAL, derper refusal oracles:** the LC-1 and LC-4 checks could pass without the eligibility filter. Now `derpprobe` uses a *registered* key, shows admit before and deny after with the deny reason and counter, and runs a live-tenant key as the control.
- **WARNING, LC-3:** now asserts that gamma's slots are the lowest-free ones.
- **WARNING, LC-7:** the kill is gated on observed partial purge, and a miss is INCONCLUSIVE.
- **WARNING, DB-1/DB-3:** their commands are in the packet.
- **WARNING, confirmation review:** the fix delta gets one confirmation review.
- **WARNING, suspend and delete:** delete takes precedence, and `/verify` keys off `deletionTimestamp` and `spec.suspend`.
- **WARNING, freshness:** the contradictory freshness sentence is fixed.
- **SUGGESTION, admission policy:** the delete policy keeps `failurePolicy: Fail`, and SEC-9 checks the binding.

### Unresolved review findings

The two-round cap is reached. The round-2 fixes above are **not re-vetted** by any judge, and round 2 itself was not cross-model. Execute must treat them as open until the boundary exercises them (LC-1, LC-3, LC-4, LC-7, REG-1/SEC-7, SEC-9, DB-1, DB-3). The final cross-model diff review must include the scenario harness (`controlplane/hack/e2e/**`) in its slices.

CHANGE LIST (ordered)

1. **harden-operator-correctness**: fix the 21 final-review WARNINGs, REVOKE contention, late Gateway API discovery, and the CI wiring.
   - Scope: controlplane (cmd, controller, pgprovision, verify, hsconfig, workload, podexec) | deploy/components/monitoring | deploy/base/README | `.github/workflows/controlplane.yml` | controlplane/Makefile
   - Depends on: NONE. It goes first so later changes build on corrected code. Task 1.2 also hardens the pgprovision locking that the drop in 3.2 reuses.
   - Agent: controlplane-engineer. Complexity: L. Model class: frontier.
   - Goals: G-04.
   - Spec deltas: `tenant-database` (bounded lock wait, CONNECT-grant reconciliation, serialized REVOKE), `tenant-routing` (late Gateway API discovery, server-defaulted route fields are not drift), `shared-derp` (fan-out call accounting), `tenant-instance` (`--api-key-expiration > 0`, admin-key write-failure recovery).
   - Tasks:
     - **1.1** cmd/controller: W-02, W-03, W-04, W-06, W-07, W-09, and D-02 (Gateway API CRDs installed after operator start are discovered and the route stage converges, without a restart).
     - **1.2** pgprovision: W-13 (`SET lock_timeout` bounded by the reconcile deadline), W-15 (revoke explicit cross-tenant CONNECT grants), W-16 (rollback on a context detached with its own bound), D-01 (`REVOKE … FROM PUBLIC` serialized under the advisory lock, plus a bounded retry on XX000).
     - **1.3** verify/hsconfig/workload/deploy: W-12 (ServiceMonitor relabel drops only targets with an empty tenant label), W-17, W-19, W-20, W-21.
     - **1.4** Regression tests for the test-debt WARNINGs: W-01 (podexec fallback and response handling), W-08 (adminkey rotation and adoption), W-10/W-14 (controller credential and route paths), W-18 (verify concurrency, caching, ordering and metrics).
     - **1.5** Tooling:
       - CI: `.github/workflows/controlplane.yml` (D-03) runs build, vet, test, `golangci-lint` and the `kustomize build` loop.
       - Makefile: W-05 (`verify-generated` also fails on untracked output).
       - README: W-11 (the README runbook maps hyphens to underscores).
       - D-04 decision note in `controlplane/README` or `deploy/base/README.md`.

2. **extend-tenant-lifecycle-api**: Tenant spec and status fields, plus the operator flags for the lifecycle.
   - Scope: `controlplane/api/v1alpha1`, CRD, `gen` client (controlplane-local), `cmd/operator` flags
   - Depends on: harden-operator-correctness (both touch `cmd/operator/main.go`)
   - Agent: controlplane-engineer. Complexity: M. Model class: frontier.
   - Goals: G-01. Spec delta: `tenant-model` (ADDED: Suspend field, Per-tenant image field, Lifecycle flags).
   - Tasks:
     - **2.1** Spec, status and flags:
       - `spec.suspend` (bool, default false).
       - `spec.headscaleImage` (optional string; CEL requires the form `<repo>[:tag]@sha256:<64 hex>`).
       - Status:
         - `purgeAfter` (time);
         - `headscaleImage` (observed);
         - conditions `Suspended` and `Deleting`, with reasons `GracePeriod`, `Purging`, `PurgeFailed`;
         - `Ready` reason `Suspended`.
       - Flags:
         - `--deletion-grace-period`: default `168h`, must be > 0;
         - `--prefix-quarantine`: default `720h`, must be ≥ 0.
       - Regenerate the CRD and deepcopy.
     - **2.2** Tests:
       - envtest for the CEL acceptance and rejection of `headscaleImage` (tag-only, malformed digest, valid);
       - unit tests for flag validation: `--deletion-grace-period` refuses 0 and negative values; `--prefix-quarantine` refuses negative values and **accepts 0** (no quarantine).

3. **release-tenant-resources**: delete with a grace period, ownership-guarded purge, and quarantined prefix release.
   - Scope: `internal/ipam`, `internal/pgprovision`, `internal/controller` (delete flow), `internal/verify` (eligibility), `deploy/base/rbac`, `deploy/base/admission`
   - Depends on: extend-tenant-lifecycle-api
   - Agent: controlplane-engineer. Complexity: L. Model class: frontier.
   - Goals: G-01.
   - Spec deltas:
     - `tenant-model` MODIFIED: "Deletion" now means grace, then purge, then finalizer removal.
     - `tenant-database` ADDED: "Tenant database teardown".
     - `tenant-routing` MODIFIED: the route is removed at deletion start.
     - `shared-derp` MODIFIED: "Fan-out decision" excludes Deleting and Suspended tenants (deny).
   - Tasks:
     - **3.1** IPAM `Release`:
       - It is a CAS write on the ledger ConfigMap that moves the tenant's `/22` and `/64` *together* into a quarantine record `{prefixes, releasedAt}`.
       - `choose` treats quarantined prefixes as used until `releasedAt + quarantine`, using an injectable clock.
       - It is idempotent: releasing an absent tenant is a no-op, and releasing twice yields one record.
       - Unit tests:
         - with quarantine 0, the lowest-free-slot rule reuses the released slot (this proves the test can detect reuse);
         - with quarantine > 0, it is not reused;
         - after expiry, it is reused;
         - concurrent `Release` and `Allocate` with injected resourceVersion conflicts.
     - **3.2** pgprovision `Drop(name, ownerUID)`:
       - It runs under the same advisory lock with a bounded `lock_timeout`.
       - It never drops a database or role whose ownership stamp does not carry this Tenant's UID (`ownership.go`): foreign-stamped or unstamped objects are **not owned**. `Drop` returns "skipped: not owned" for them, not an error, so the purge continues. `PurgeFailed` is reserved for errors on objects the Tenant does own. Example: a Tenant over a pre-existing foreign `hs_<name>` (SEC-7's `sec7f`, `DatabaseRefused`) deletes cleanly and leaves the foreign database and role untouched.
       - Order: terminate sessions, `DROP DATABASE`, then `DROP ROLE`.
       - It is idempotent when the objects are already absent.
       - Tests:
         - a foreign or missing UID stamp is skipped, the objects survive, and the call reports skipped rather than an error;
         - absent objects make it a no-op;
         - a session is terminated;
         - a lock timeout is surfaced as an error.
     - **3.3** Controller delete flow:
       - **Quiesce** (immediately on DeletionTimestamp):
         - scale the Deployment to 0;
         - delete the HTTPRoute;
         - set `Deleting=True/GracePeriod` and record `purgeAfter = quiesce time + grace` **once** (annotation `tenancy.know-me.tools/purge-after`, mirrored to status), so a Tenant deleted under the old operator gets a full grace period after upgrade instead of purging at once;
         - requeue at `purgeAfter`.
       - **Purge** (`now ≥ purgeAfter`), steps in strict order:
         1. drop the DB and role;
         2. delete namespace `tenant-<name>` and wait until it is gone;
         3. release the prefixes into quarantine;
         4. remove the finalizer.
       - **Skipped objects:** a database or role skipped as not owned is recorded in the Tenant event and status message, and the purge proceeds.
       - **Failure:** an error on an owned object at any step sets `Deleting=False/PurgeFailed`, keeps the finalizer and retries with backoff. Prefixes are never released before steps 1 and 2 are confirmed.
       - **Restart safety:** every step is idempotent, so a restart or a leader change resumes from the first unfinished step.
       - **RBAC:** add `namespaces delete`.
       - **Admission:** extend `tenant-namespace-identity` to the `DELETE` operation (using `oldObject`), so the operator can delete only namespaces named `tenant-*` that carry the tenant label. The policy keeps `failurePolicy: Fail`, and its binding matches the operator ServiceAccount for namespace DELETE.
       - envtest covers:
         - quiesce;
         - grace expiry with a fake clock;
         - failure injection at each purge step;
         - two concurrent reconcilers producing exactly one quarantine record.
     - **3.4** `/verify` eligibility:
       - The fan-out skips any Tenant with a non-zero `metadata.deletionTimestamp` or with `spec.suspend: true`, read from the informer cache. It keys off these fields directly, not off status conditions, so the deny does not wait for a status write.
       - Each skip records `controlplane_verify_decisions_total{decision="deny",reason="tenant_deleting"|"tenant_suspended"}` when the key belongs only to skipped tenants.
       - **Attribution (spec-architect design decision 10, release-tenant-resources/design.md):** a skipped tenant is scaled to 0 and cannot be asked, so the deny reason comes from a bounded record of each key's last admitting tenant. That record is **never used to admit**, and cached admits from a now-ineligible tenant are dropped. The plan owner accepted this on 2026-11-14 as filling a gap in 3.4.
       - A node key registered only in a skipped tenant is therefore denied.
       - Unit tests cover deleting, suspended and normal tenants.

4. **tenant-suspend-resume**: `spec.suspend` scales the tenant to zero and denies its relay admissions.
   - Scope: `internal/controller`, `internal/workload`
   - Depends on: release-tenant-resources (it shares the eligibility filter from 3.4 and the controller stage ordering)
   - Agent: controlplane-engineer. Complexity: M. Model class: frontier.
   - Goals: G-01. Spec delta: `tenant-instance` (ADDED: "Suspend and resume").
   - Task:
     - **4.1** Suspend and resume:
       - `suspend: true` sets Deployment replicas to 0, `Suspended=True`, and `Ready=False/Suspended`.
       - The admin-key and pre-auth stages are skipped and not marked failed.
       - No keys are rotated or minted while suspended.
       - `suspend: false` restores 1 replica with the same PVC.
       - When the instance is Ready again, the key stages run normally without minting new keys (the existing rotation rules apply).
       - **Delete takes precedence:** once `deletionTimestamp` is set, `spec.suspend` is ignored. A deleting Tenant patched to `suspend: false` stays at 0 replicas.
       - envtest: suspend, resume, no new pre-auth key minted, and a deleting Tenant that stays at 0 after `suspend: false`.

5. **per-tenant-headscale-version**: per-tenant image override, rolled forward.
   - Scope: `internal/controller`, `internal/workload`
   - Depends on: extend-tenant-lifecycle-api. It is parallel with change 4 by file scope (`workload/deployment` vs suspend replicas), but sequenced after 4 to avoid merge contention on `stages.go`.
   - Agent: controlplane-engineer. Complexity: M. Model class: frontier.
   - Goals: G-01. Spec delta: `tenant-instance` (ADDED: "Per-tenant headscale image").
   - Task:
     - **5.1** Image override:
       - The Deployment image is `spec.headscaleImage` if set, otherwise the operator default, with `workload.ValidateImage` applied to both.
       - `status.headscaleImage` is set only after the rollout completes (`observedGeneration` and `updatedReplicas == availableReplicas == 1`).
       - The condition `InstanceReady` reason `Upgrading` is used during the rollout.
       - Clearing the field returns to the default.
       - Tests: override applied to one tenant only, observed image after rollout, default fallback.

6. **lifecycle-acceptance**: extend the threat model and the e2e harness for the lifecycle, then run a security review and remediate.
   - Scope: `.agent-team/findings/security/`, `controlplane/hack/e2e/**`, e2e overlay
   - Depends on: changes 1–5. Task 6.1 may start once change 3 is written. 6.3 runs only after the complete implementation.
   - Agents:
     - 6.1 and 6.3: security-reviewer;
     - 6.2 and 6.4: controlplane-engineer.
   - Complexity: L. Model class: frontier.
   - Goals: G-01, G-04, G-05. Spec delta: `tenant-isolation-acceptance` MODIFIED:
     - add scenarios LC-1..LC-7 and SEC-9;
     - teardown and SEC-7 restore use real deletion;
     - the final evidence run must cover every scenario.
   - Tasks:
     - **6.1** Threat-model update (`threat-model.md` §lifecycle) covering:
       - the destructive purge (DROP as superuser, namespace delete RBAC);
       - prefix reuse;
       - `spec.headscaleImage` as code execution, inside the tenant namespace, with the tenant's DB credential (only cluster admins edit Tenants);
       - suspend and relay;
       - the grace-period data exposure.
     - **6.2** Harness:
       - scenarios LC-1..LC-7, SEC-9 and DB-1..DB-3;
       - a second headscale image built from this tree with a distinct build label (a different digest), for LC-5;
       - the e2e operator flags `--deletion-grace-period=90s` and `--prefix-quarantine=720h`;
       - cleanup and SEC-7 restore rewritten for real deletion, with NB2 re-verified;
       - the overall verdict requires every scenario to PASS.
     - **6.3** Security review of the complete implementation (findings → `review-lifecycle.md`).
     - **6.4** Remediation of blocking findings, and a re-review.

7. **lifecycle-operator-docs**: runbooks and limitations for delete, suspend, upgrade and the new flags.
   - Scope: `docs/multi-tenancy/**`
   - Depends on: lifecycle-acceptance (the docs cite boundary evidence)
   - Agent: docs-writer. Complexity: M. Model class: standard.
   - Goals: G-01, G-04. Spec delta: `operator-docs` MODIFIED (documents delete, suspend, upgrade, flags, quarantine arithmetic, CI and the vendor-hash decision).
   - Tasks:
     - **7.1** (pre-boundary, drafting) Update `tenants.md`:
       - delete (grace and purge; emergency finalizer removal and its consequences);
       - suspend and resume;
       - upgrade (roll forward, no rollback);
       - flags.
       Update `limitations.md`: lifecycle table, accepted-risk wording, pool arithmetic. Update `install.md`: flags and CI. These are written from the code and the contract, and verification-status statements are left as `PENDING-BOUNDARY` markers.
     - **7.2** (**post-boundary**) Replace every `PENDING-BOUNDARY` marker with the boundary run's evidence (run ID, scenario verdicts), and do a verification reading of every page against the code. This runs after the boundary and before the final review, so the reviewed and archived docs cite real evidence. A docs-only edit does not invalidate product evidence.

EXECUTION ROUND ORDER

- Round 1: harden-operator-correctness
- Round 2: extend-tenant-lifecycle-api
- Round 3: release-tenant-resources (6.1 threat model may start once 3.3 is written)
- Round 4: tenant-suspend-resume, then per-tenant-headscale-version
- Round 5: lifecycle-acceptance (6.2 harness; 6.3 review only after the complete implementation; 6.4 remediation)
- Round 6: lifecycle-operator-docs task 7.1 (drafting only)
- **Boundary** (single run, VLBV): the packet below. Prerequisite: `tscli` installed (D-07).
- Task 7.2 (post-boundary docs evidence and verification reading)
- **Final QA gate:** `refine-validate` per change (D-05), then the cross-model diff review of the cumulative diff, including the D-06 re-review.
- **Re-run rule:** if the QA gate or the review leads to *any* change under `controlplane/`, `deploy/`, `.github/workflows/` or `controlplane/hack/`, the full boundary packet re-runs on the fixed tree, into a new dated evidence folder, before verify/archive. Docs-only fixes re-run nothing but the docs reading. Archive happens only on a tree whose evidence is fresh under the freshness keys.
- **Confirmation cycle:** fixes from the QA gate or the review get one confirmation pass, run alongside the boundary re-run: a cross-model diff review of the fix delta only, plus `refine-validate` for the affected changes. A second BLOCK escalates to the operator.
- verify/archive.

## Task model assignments

| Phase | Change | Task | Work | Model | Effort | Why | Route | Invocation | Alternative | Status | Prereqs |
|---|---|---|---|---|---|---|---|---|---|---|---|
| tenant-lifecycle-hardening | harden-operator-correctness | 1–5 | [1.1–1.5] correctness fixes, regression tests, CI | anthropic/claude-opus-5-5 | high | Concurrency and admission defects need frontier reasoning; same role as last phase | Claude Code native | Agent tool, subagent_type=controlplane-engineer; cwd repo root; scope the named task; result → openspec/changes/harden-operator-correctness/ + execution.md | lead (opus) in-thread | configured; role exercised 2026-11-11..13 | none |
| tenant-lifecycle-hardening | extend-tenant-lifecycle-api | 1–2 | [2.1–2.2] API fields, CEL, flags | anthropic/claude-opus-5-5 | medium | CRD/CEL correctness; CEL defect class recurred last phase | Claude Code native | subagent_type=controlplane-engineer | lead in-thread | configured, exercised | none |
| tenant-lifecycle-hardening | release-tenant-resources | 1–4 | [3.1–3.4] IPAM release, Drop, delete flow, verify eligibility | anthropic/claude-opus-5-5 | high | Irreversible operations; ordering and idempotency | Claude Code native | subagent_type=controlplane-engineer | lead in-thread | configured, exercised | none |
| tenant-lifecycle-hardening | tenant-suspend-resume | 1 | [4.1] suspend/resume | anthropic/claude-opus-5-5 | medium | Stage-ordering interaction with key rotation | Claude Code native | subagent_type=controlplane-engineer | lead in-thread | configured, exercised | none |
| tenant-lifecycle-hardening | per-tenant-headscale-version | 1 | [5.1] image override | anthropic/claude-opus-5-5 | medium | Rollout observation semantics | Claude Code native | subagent_type=controlplane-engineer | lead in-thread | configured, exercised | none |
| tenant-lifecycle-hardening | lifecycle-acceptance | 1, 3 | [6.1, 6.3] threat model, security review | anthropic/claude-opus-5-5 | high | Separate-context adversarial security reasoning, read-only | Claude Code native | subagent_type=security-reviewer (Read/Glob/Grep only); lead saves output | lead in-thread (not independent) | configured, exercised | none |
| tenant-lifecycle-hardening | lifecycle-acceptance | 2, 4 | [6.2, 6.4] harness, remediation | anthropic/claude-opus-5-5 | high | Bash/k8s harness with oracles and negative controls | Claude Code native | subagent_type=controlplane-engineer | lead in-thread | configured, exercised | k3d 5.9.0, OrbStack running |
| tenant-lifecycle-hardening | lifecycle-operator-docs | 1–2 | [7.1–7.2] docs and verification reading | anthropic/claude-sonnet-5-5 | medium | Prose accuracy against evidence | Claude Code native | subagent_type=docs-writer | opus | configured, exercised | boundary evidence |
| tenant-lifecycle-hardening | (all) | final-review | Cross-model diff review of the cumulative diff `7f83cd05..HEAD`, sliced by package | moonshot/k3.1-pro-highspeed (fallback minimax/MiniMax-M3) | n/a | Cross-model independence | liter-llm REST :4000 | adversarial-review --mode diff, hand-sliced packets (the packet builder cannot review committed branches); env overrides + CLAUDE_PLUGIN_ROOT | harness-native subagent (recorded as same-family) | verified 2026-11-14 (assess) | per-run env overrides until models.toml is changed |
| tenant-lifecycle-hardening | (debt D-06) | re-review | Cross-model re-review of previous-phase slices `cmd`, `workload-hsconfig` | minimax/MiniMax-M3 or moonshot/k3.1-pro-highspeed | n/a | Closes D-06 | liter-llm REST | as above, on the current files | none (must be cross-model to close D-06) | configured | as above |

## Contract binding

Contract: `.kbd-orchestrator/phases/tenant-lifecycle-hardening/adopted-contract.json` (the digest is recorded by `kbd-contract-adopt.sh`; see the handoff identity). Scenario → owner task (`<change>/<kbd-apply ordinal>`):

| Scenario | Name | Owner task | Oracle | Negative control |
|---|---|---|---|---|
| LC-1 | Delete quiesces and holds data | release-tenant-resources/3 | gamma-c1 Running; its registered key probed (all admitted) until every operator replica logged `verify decision=admit` for it, at most 20 waves; if the derper's `/verify` client reaches only some replicas, every replica that denies the key after the transition must be one that admitted it during priming and must deny with the attributed reason (else INCONCLUSIVE); `kubectl delete tenant gamma` (with the group); within 60 s of gamma's deletionTimestamp `Deleting=True/GracePeriod`, Deployment replicas 0, no HTTPRoute; `purgeAfter - deletionTimestamp` in 90..105 s; `https://gamma.know-me.tools/health` not 200; `hs_gamma` database and role kept, the role with `rolcanlogin = f` (L6, review-lifecycle R-10), namespace (Active) and PVC kept; the same key probed: all refused, a deny with `reason=tenant_deleting` logged by the replica that answered (named), the summed counter `{decision="deny",reason="tenant_deleting"}` up by at least 1, per-replica deltas recorded | in the same window bravo-c1's registered key is admitted; alpha-c1 pings alpha-c2 |
| LC-2 | Purge after grace releases everything | release-tenant-resources/3 | After `purgeAfter`: Tenant gamma is gone; namespace tenant-gamma is gone; `pg_database`/`pg_roles` contain no `hs_gamma`; the IPAM ledger has no gamma allocation and exactly one quarantine record holding gamma's previous `/22` **and** `/64` with `releasedAt` set | `hs_alpha` and `hs_bravo` still exist and alpha's role connects to `hs_alpha`; alpha and bravo stay Ready |
| LC-3 | Released prefixes are quarantined | release-tenant-resources/1 | Just before delta is created, the harness computes from the ledger the lowest IPv4 and IPv6 slots that are neither allocated nor quarantined, and records them. It asserts that gamma's quarantined `/22` and `/64` are below those slots, so gamma's slots would be the lowest choice if quarantine were ignored. Then delta's `ipv4Prefix` and `ipv6Prefix` both differ from gamma's and equal the recorded lowest non-quarantined slots | Unit test (in the boundary `go test`): with quarantine 0 the same release-then-allocate sequence returns gamma's slots, proving the check detects reuse |
| LC-4 | Suspend denies, resume restores | tenant-suspend-resume/1 | alpha-c1's registered key probed (all admitted) until every operator replica logged `verify decision=admit` for it, at most 20 waves; if the derper's `/verify` client reaches only some replicas, every replica that denies the key while alpha is suspended must be one that admitted it during priming and must deny with the attributed reason (else INCONCLUSIVE). Before suspend, `derpprobe` with alpha-c1's registered private key is admitted (`verify decision=admit` for that key). `kubectl patch tenant alpha --type merge -p '{"spec":{"suspend":true}}'` → within 60s `Suspended=True`, `Ready=False/Suspended`, replicas 0; the same probe with the same key is refused, with `verify decision=deny reason=tenant_suspended` and that counter increased. Then `suspend:false` → alpha-c1/alpha-c2 return online with the same node IDs and IPs and no re-auth; the alpha pre-auth key ID annotation is unchanged; the probe is admitted again | While alpha is suspended, a probe with bravo-c1's key is admitted, bravo-c1 pings bravo-c2, and bravo's pod UID is unchanged |
| LC-5 | Per-tenant upgrade rolls forward | per-tenant-headscale-version/1 | Setting `spec.headscaleImage` on bravo to the second build's digest changes only tenant-bravo's Deployment image; `status.headscaleImage` reports it after the rollout; bravo-c1/bravo-c2 return online with the same node IDs; alpha's pod UID and image are unchanged | `spec.headscaleImage: headscale:tag-without-digest` is rejected at admission (CEL) and the Tenant is unchanged |
| LC-6 | Purge with Postgres unreachable never half-releases | release-tenant-resources/3 | epsilon deleted; before purgeAfter the Postgres rule of NetworkPolicy `controlplane-system/controlplane-operator-egress` is removed by a JSON patch (with a `test` op; saved as `lc6-egress-patch.json`) and the operator's open Postgres sessions are terminated; after purgeAfter `Deleting=False/PurgeFailed` with a message containing `1 (drop database and role hs_epsilon)` (the step-1 wording of `purge()` in `internal/controller/delete.go`: the failure is at step 1, review-lifecycle R-09), `hs_epsilon` still in `pg_database`, the finalizer kept, namespace tenant-epsilon Active, epsilon's allocation still in the ledger and no quarantine record | the saved rules merged back (restore pushed first), a poke: epsilon purges as in LC-2 |
| LC-7 | Leader loss mid-purge releases exactly once | release-tenant-resources/3 | With 2 operator replicas, delete Tenant zeta. The harness kills the leader pod only after observing partial purge progress: `hs_zeta` is dropped while namespace tenant-zeta still exists or is Terminating. It records the leader identity before and after and the purge step at kill time. zeta is then fully purged (LC-2 oracle for zeta) and the ledger has exactly one quarantine record for zeta's prefixes. If the kill did not land mid-purge, the attempt is INCONCLUSIVE and retried (within the repair budget), never PASS | envtest (in boundary `go test`): two reconcilers on the same Tenant with a shared ledger yield exactly one quarantine record; the same test with the idempotency guard disabled (test hook) yields a detected duplicate |
| SEC-9 | Operator namespace deletion is confined | release-tenant-resources/3 | VAP `tenant-namespace-identity` has `failurePolicy: Fail` and a rule matching namespace DELETE; its binding exists with `validationActions` containing `Deny` and no `matchResources`; `kubectl delete namespace <ns> --dry-run=server --as <operator SA>`: `default` is refused (Kubernetes' namespace protection refuses it before admission; the refusing component is recorded), and a non-tenant namespace `sec9-plain` and an unlabelled namespace `tenant-fake` (both created as cluster-admin, removed afterwards) are each refused by `tenant-namespace-identity` | the same dry-run on `tenant-alpha` is allowed (it stays Active) |
| LC-8 | Malformed ledger key never half-releases (L7) | release-tenant-resources/1 | `quarantine.x.0` with a malformed value merged into the ledger (restore pushed first); kappa deleted; after purgeAfter `Deleting=False/PurgeFailed` with a message naming step `3 (release`, kappa's allocation and the bad key still in the ledger; live tenants' Ready recorded as an observation | the bad key removed (merge patch to null), a poke: kappa purges as in LC-2 |
| LC-9 | Grace clock cannot be shortened (L5) | release-tenant-resources/3 | iota is created with `purge-after: 2000-01-01T00:00:00Z`; after `kubectl delete`, `status.purgeAfter >= deletionTimestamp + 90 s`; the annotation is patched back to 2000-01-01 inside the grace period (its read-back within 30 s is recorded); the operator's `Purged` event for iota is at least 90 s after the deletionTimestamp | the clock does run: iota is purged as in LC-2 |
| SEC-10 | Nulled database stamp does not wedge purge (L3) | release-tenant-resources/2 | eta deleted after the fixture; purged as in LC-2; a Warning `DatabaseStampMissing` event for eta | the fixture (recorded before the deletes): `hs_eta` carried eta's `tenant-uid` stamp, tenant role `hs_eta` ran `COMMENT ON DATABASE hs_eta IS NULL` successfully, the stamp reads NULL afterwards |
| SEC-11 | Cross-database grant does not block role drop (L4) | release-tenant-resources/2 | theta deleted after the fixture; purged as in LC-2 (role `hs_theta` gone); `hs_bravo` exists, bravo Ready, `/api/v1/health` 200; the harness then drops its fixture table | the fixture: as `hs_bravo` in `hs_bravo`, `CREATE TABLE e2e_sec11` and `GRANT SELECT … TO hs_theta`; `has_table_privilege` true and a `pg_shdepend` row of hs_theta in hs_bravo |
| SEC-12 | Non-allowlisted image override refused (L14) | per-tenant-headscale-version/1 | delta's `spec.headscaleImage` set to `registry.invalid/e2e/headscale@sha256:<64 a>` (digest-pinned, so CEL admits it; the repository is not allowlisted): `InstanceReady=False/ConfigInvalid`; the Deployment image and generation unchanged 10 s later | the override removed: delta back to `InstanceReady=True` and Ready |
| SEC-13 | Purge holds without the namespace-delete guard (L2, R-04) | release-tenant-resources/3 | sec13 deleted; 15 s before purgeAfter binding `tenant-namespace-identity` is saved and deleted (restore pushed first); `Deleting=False/PurgeFailed` naming the namespace delete guard; namespace tenant-sec13 Active without a deletionTimestamp; while the guard is broken `hs_sec13` is still in `pg_database` and `pg_roles` (count 1 each: the guard is checked before step 1 when the namespace exists, review-lifecycle R-04); the binding restored and its live `.spec` compared with the saved copy's `.spec` (equal, with `Deny`; R-11) before anything else runs. A failed restore or a `.spec` mismatch stops the run, and the EXIT trap retries it | after the restore, a poke: sec13 purges as in LC-2 |
| SEC-14 | Forged foreign stamp on own database does not wedge purge (R-01) | release-tenant-resources/2 | sec10b deleted after the fixture; purged as in LC-2 (`hs_sec10b` dropped, role gone) although its stamp names a foreign UID; a Warning `DatabaseStampForged` event for sec10b; the role's stamp and the database owner before the delete are recorded | the fixture, recorded before the delete: `hs_sec10b` carried sec10b's own stamp, tenant role `hs_sec10b` ran `COMMENT ON DATABASE hs_sec10b IS 'tenancy.know-me.tools/tenant-uid=00000000-0000-0000-0000-000000000000'` successfully, and the comment reads exactly that value |
| SEC-15 | Peer-tenant database settings cannot block role drop (R-02, RR-01) | release-tenant-resources/2 | three sub-cases, each with a fresh tenant created when SEC-15 starts: **ro** (sec11b-ro) as `hs_bravo` `ALTER DATABASE hs_bravo SET default_transaction_read_only = on`; then **nc** (sec11b-nc) `ALTER DATABASE hs_bravo ALLOW_CONNECTIONS false`; then **role** (sec11b-role) as `hs_bravo` `ALTER DATABASE hs_bravo SET role = 'hs_bravo'` (RR-01: the admin would assume that role at session start in hs_bravo and `DROP OWNED` would be denied). hs_bravo's `datallowconn` and database-level settings (including `role`) are recorded first; each tenant is deleted, the tamper applied 10 s before its purgeAfter (restore pushed first), the tenant purges as in LC-2 (role gone); the tamper is undone as the superuser as soon as the tenant is gone, and hs_bravo's `datallowconn` and settings must equal the recorded ones, bravo Ready (within 300 s) and `/api/v1/health` 200 before the next sub-case. ro: bravo's sessions opened under the tamper are terminated after the restore (they keep the read-only default). nc (RR-06): the state right after the purge must equal the state read back after the tamper (`datallowconn` false: the operator closed what it opened), and the tenant must have a Warning `DependentDatabaseReopened` event naming hs_bravo and no `DependentDatabaseLeftOpen` event. The last `Deleting` message seen (R-02 names the blocking database) is recorded. Each sub-case's verdict is recorded as observation `subcase.ro`, `subcase.nc`, `subcase.role`; SEC-15 is PASS only when all three pass. A failed restore stops the run | the fixtures: before the deletes, as `hs_bravo` in `hs_bravo`, `CREATE TABLE e2e_sec11b` and `GRANT SELECT … TO hs_sec11b_ro` / `hs_sec11b_nc` / `hs_sec11b_role` (privilege true, a `pg_shdepend` row each); before each purge the tamper reads back as the superuser (`default_transaction_read_only=on`; `datallowconn` false; `role=hs_bravo`) while the tenant still exists in `Deleting=True/GracePeriod`, so the tamper landed before the purge (RR-06). Postgres refuses `ALLOW_CONNECTIONS false` for the session's own database and a tenant role connects only to its own: when `hs_bravo` is refused, the superuser sets the same state and the evidence says so |
| DB-1 | ServiceMonitor keeps tenant targets (W-12) | harden-operator-correctness/3 | `kustomize build deploy/overlays/dev-monitoring` renders the final relabel rule with an explicit non-empty `regex` that matches only an empty tenant label; the render check asserts it | The render check fails when fed the pre-fix ServiceMonitor fixture (regex omitted) |
| DB-2 | Gateway API discovered after start (D-02) | harden-operator-correctness/1 | envtest (in boundary `go test`): manager starts without Gateway API CRDs; the CRDs are installed afterwards; the route stage of a Tenant converges without restarting the manager | The same test with discovery disabled (test hook) leaves the route stage at reason `GatewayAPIUnavailable` |
| DB-3 | CI workflow runs the module checks (D-03) | harden-operator-correctness/5 | `actionlint .github/workflows/controlplane.yml` exits 0 and the workflow's run steps contain the controlplane build, vet, test, lint and kustomize-render commands; a CI run on GitHub is NOT_EXERCISED unless a push is authorized | actionlint fails on a fixture copy with a broken `on:` block |
| REG-1 | Previous scenarios still pass | lifecycle-acceptance/2 | SC-1..SC-11 and SEC-1..SEC-8 each report PASS **in the same run** as the scenarios above. SEC-7's restore deletes `sec7c` and `sec7f` through the operator without touching finalizers: both Tenants disappear, `hs_sec7c` is purged (owned), and the foreign `hs_sec7f` database and role still exist afterwards (skipped as not owned) until the harness removes its own fixture | Each regression scenario keeps its previous-phase negative control |

**Budgets:**
- 900 min wall time;
- 2500 tool calls;
- 3 repair attempts per failing scenario;
- no-progress limit 3;
- tokens UNKNOWN (fallback: the tool-call ceiling).

Exhaustion → checkpoint + BLOCKED, never a silent pass.

**Freshness keys:**
- contract digest and plan revision;
- change spec digests;
- the git tree hash of `controlplane/` and `deploy/`;
- the operator, headscale (both builds), tailscale-client and derper image digests;
- the Envoy Gateway, cert-manager and k3d versions.

A change to any key invalidates only the evidence that depends on it. The single boundary run starts only after 6.4 and its re-review are finished.

**Contract adoption:** `bash "$KBD_PACKAGE_ROOT/shared/scripts/kbd-contract-adopt.sh" .kbd-orchestrator/phases/tenant-lifecycle-hardening/adopted-contract.json`. `KBD_PACKAGE_ROOT` resolves to the installed pack generation `~/.prometheus/plugins/prometheus-skill-pack/generations/8f1d6344…/`; the script was confirmed present there on 2026-11-14. Signed amendments use `shared/scripts/kbd-scope-authority-template.sh` from the same root, with `ssh-keygen -Y sign -n prometheus-kbd-scope-amendment` and the operator's key, as last phase.

**Boundary execution packet** (single run, post-implementation only; prerequisite: `tscli` on PATH):
- `go build ./... && go test ./...` (root; the blocking `tests-pass` constraint, with no exemption)
- `cd controlplane && go build ./... && go vet ./... && go test ./...`
- `for d in deploy/base deploy/overlays/*/; do kustomize build "$d" >/dev/null || exit 1; done`
- `actionlint .github/workflows/controlplane.yml && ! actionlint controlplane/hack/fixtures/ci-broken-on.yml` (DB-3 and its negative control)
- `bash controlplane/hack/check_monitoring_render.sh` (DB-1: asserts the relabel `regex` on the `deploy/overlays/dev-monitoring` render, and asserts that the same check fails on `controlplane/hack/fixtures/servicemonitor-prefix.yaml`; written in task 1.3)
- `bash controlplane/hack/e2e/run.sh --cluster tlh-e2e --evidence .kbd-orchestrator/phases/tenant-lifecycle-hardening/evidence/<UTC stamp>/e2e.json`

COMMANDS TO RUN
/opsx:new harden-operator-correctness
/opsx:new extend-tenant-lifecycle-api
/opsx:new release-tenant-resources
/opsx:new tenant-suspend-resume
/opsx:new per-tenant-headscale-version
/opsx:new lifecycle-acceptance
/opsx:new lifecycle-operator-docs

PLAN COMPLETE
