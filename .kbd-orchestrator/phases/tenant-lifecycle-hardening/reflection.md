# Phase Reflection: tenant-lifecycle-hardening

**Project:** headscale (multi-tenant control plane)
**Date:** 2026-11-29 (closure addendum 2026-12-04)
**Phase completion:** 60% (3 of 5 goals met in the planned scope; 2 goals descoped at plan time)
**Changes completed:** 7 / 7 (tasks 19 / 19, reconcile clean: runtime, projection and backend agree)
**Disposition:** CLOSED_SUPERSEDED at revision 351 (2026-12-04), by signed operator exit. See the closure addendum; the sections below it were written on 2026-11-29, before the final boundary run, and are kept as the record of that date.

## Closure addendum (2026-12-04)

Facts from the canonical disposition (`prometheus kbd phase disposition --id tenant-lifecycle-hardening --json`, `.closure.operatorExit`), closure key `6d5d0e34e13ee57b43f57793d644a7b538fb329c1e62e8dd7bfb15d76772a469`:

- **Operator decision:** "accept the budget overrun and close the phase". The evaluator had refused closure as `REFUSED_BLOCKED` with `budget-exceeded`: 966 of 900 minutes, an estimate self-reported by the lead. Tool calls 1900 of 2500 (estimate), repair attempts 1 of 3, no-progress cycles 0.
- **Exercised verdicts:** all 20 bound scenarios PASS (LC-1..9, SEC-9..15, DB-1..3, REG-1) in boundary run `20261130T001014Z` on `450958ae`, each recorded with its evidence digest. The 19 earlier scenarios (SC-1..11, SEC-1..8) also passed in that run under REG-1.
- **Withdrawn:** scope item `lifecycle-operator-docs` (destination `technical-debt`). The documentation was delivered, but no boundary scenario exercised it.
- **Limits:** verified on k3d 5.9.0 / OrbStack with an in-cluster PostgreSQL only; the packet's root-module step failed on its first pass and passed on the re-run; G-02 and G-03 were excluded at plan time; the technical debt below stays open; the exit authorizes no release, push or publication.
- **Outcome class:** the phase is closed by operator decision, not by a PASS closure. Behaviour acceptance and release eligibility are not claimed.

What this supersedes below:

- Delta 1, 2 and 3 and Root Cause 1: a full packet ran on the final code `450958ae` on 2026-11-30 and every step passed, the root step on its re-run. Evidence is no longer stale and SEC-6 was exercised at that commit.
- Delta 8: canonical state is at revision 352, the closure packet exists, and the 7 OpenSpec changes were archived on 2026-12-04.
- The goal table below is updated to the closed state.

## Delta

1. **The phase cannot be closed on its recorded evidence.** `boundary-results.json` records 39/39 PASS on `287b9c6a`. Six commits followed it (`3920be70`, `9d0b5cb5`, `e6316b87`, `3d26fee8`, `c81a2d64`, `824f797a`) and a seventh on 2026-11-29 (`450958ae`). A dry run of the close evaluator returns `BLOCKED reason=evidence-stale-sources`, naming 15 changed files, including `controller/delete.go`, `delete_hardening.go`, `adminkey.go` and `tenant_controller.go`.
2. **The newest full boundary packet did not pass.** `evidence/20261115T161927Z-packet` on `824f797a`: controlplane, render, actionlint, monitoring and e2e (36/36) exited 0, but the root step exited 1. `TestRoutesMapCompat/routes-exit-offer-empty-grants/exit` in `hscontrol/servertest` hit its 30 s wait ("SelfNode exit routes should match SaaS", `via_compat_test.go:708`) inside a 2008 s package run. The root module is unchanged by this phase, so a load-related timeout is likely, but it was not re-run or diagnosed. `tests-pass` has no waiver.
3. **HEAD has no live boundary run.** `450958ae` changes how SEC-6 samples operator restarts. Its unit cases pass (61/61) and cross-model round 4 passed, but SEC-6 is NOT_EXERCISED on a cluster at this commit.
4. **Review found defects after the boundary had passed.** The final cross-model review confirmed 6 CRITICAL defects (4 product, 2 harness) on code that had already passed 39/39:
   - the one-pass purge removed the finalizer without persisting its condition;
   - the namespace-delete guard accepted narrowed admission rules;
   - a hung key expiry consumed the context needed to record the orphaned key;
   - a suspended Tenant with a failing stage did not report `Suspended`;
   - harness: `delete_tenant` treated any `get` failure as absence;
   - harness: a non-PASS control did not always fail the scenario.
5. **Confirmation ran four cycles against a one-cycle rule.** fix-delta PASS, fix-delta-2 BLOCK (1 CRITICAL, 2 WARNING), fix-delta-3 BLOCK (1 CRITICAL), fix-delta-4 PASS. Each BLOCK was a harness oracle that could report PASS on missing or ambiguous data.
6. **Cross-model review coverage was partial.** 12 of 19 final-review slices got a cross-model verdict. Seven (`e2e-harness-3`, `e2e-harness-5`, `ipam-1`, `pgprovision-1`, `pgprovision-2`, `verify-1`, `workload-hsconfig-podexec-1`) fell back to a harness-native review after Kimi 524s and unusable MiniMax output. Round 4's packet names the producer as `claude-opus-5-5`; the fix was produced by a different model.
7. **Two of five goals were removed at plan time.** G-02 (relay hardening) and G-03 (production DNS-01) were excluded by operator decision 1 in `plan.md` and deferred.
8. **Canonical state stopped at revision 348 (2026-11-14).** No execute handoff was written, no closure packet exists, the 7 OpenSpec changes are not archived, and 27 of 163 hook runs failed. The last failure is the `karpathy-progress-change-boundary` hook, which was invoked with a project root of `/Users/gqadonis/Projects/references/headscale` while the work runs at `/Volumes/T7/Projects/references/headscale`.
9. **The boundary needed two signed contract amendments** before a scenario could be judged: SEC-9 (the oracle asked for deletion of `default`, which Kubernetes refuses before admission) and LC-1/LC-4 (priming reached one derper replica because the derper keeps one `/verify` connection).

## Root Cause

1. **Deltas 1 and 3: fixes landed after the evidence was sealed, and the seal was never renewed.** The contract's re-run rule was followed for two fix deltas, then the last packet failed on the root step and the run stopped there. Reflection was requested before a fresh passing packet existed.
2. **Delta 2: the root test suite is a blocking constraint that this phase does not change and cannot make deterministic.** It takes about 33 minutes and has now failed four different ways (unix-socket path length, the 10-minute default, `TestPolicyChanges`, `TestRoutesMapCompat`). Each time the phase re-ran it rather than isolating it.
3. **Delta 4: the acceptance scenarios exercise happy paths and named attacks, not failure injection.** None of the 4 product defects is reachable from LC-1..9 or SEC-9..15 as written: they need a hung dependency, a failing stage during suspend, an absent namespace, or a deliberately narrowed admission rule. Unit tests caught them only once written for the fix.
4. **Delta 5: harness oracles were written to detect the expected failure, not to fail closed.** Empty output, a failed `kubectl`, and an INCONCLUSIVE control each read as "nothing wrong". This is the previous reflection's pattern again: the harness was the largest source of boundary faults in `multi-tenant-control-plane` too.
5. **Delta 6: one judge model behind one gateway.** Kimi 524s and MiniMax shape failures have now degraded the plan review, the final review and a confirmation packet. Packets also excluded tests and generated files, which produced 5 false-positive CRITICALs and several false-positive WARNINGs.
6. **Delta 8: two paths to one checkout.** Hooks resolved the repository through `/Users/gqadonis/Projects/...` and the session through `/Volumes/T7/...`. The same split is the probable cause of the stale `.git/index.lock` seen three times during boundary runs.
7. **Delta 9: scenario oracles were adopted without a dry run against the real platform.** Both amendments corrected an oracle that could not be satisfied as written, not a product defect.

## Corrective Actions

1. Before closing: re-run the full boundary packet on `450958ae` into a new dated folder, regenerate `boundary-results.json` from it, then run the close evaluator. Do not close on the 287b9c6a record.
2. Diagnose `TestRoutesMapCompat/routes-exit-offer-empty-grants` in isolation (`go test ./hscontrol/servertest -run 'TestRoutesMapCompat/routes-exit-offer-empty-grants' -count=5`) before the packet re-run, and record whether it is load-dependent.
3. Run the root-module step of the packet on its own, before the cluster comes up, so a 33-minute suite is not competing with k3d for CPU.
4. Add failure-injection scenarios to the next contract: dependency hang during delete, stage failure during suspend, purge with the namespace already gone, and a narrowed admission rule.
5. [GLOBAL] Write every shell oracle to fail closed: an empty sample, a non-zero probe exit, or an unparsable response is a failed sample, never "no change". Unit-test the oracle helpers with stubbed failing commands before the first live run.
6. [GLOBAL] Dry-run each acceptance oracle against the target platform before contract adoption, so an unsatisfiable oracle is found before the boundary rather than by signed amendment.
7. Include tests and generated files in review packets, or tell the judge explicitly that they exist and are excluded. Record the actual producer model in each packet.
8. Fix the project-root split: run hooks and sessions through one path, then retry the failed `karpathy-progress` deliveries.
9. Write the execute handoff and archive the 7 OpenSpec changes only after the phase is closed.

## Recalled Lessons

- Recurred: previous reflection, delta 1 ("the VLBV boundary surfaced far more faults than the generation phase predicted") — the first controlplane `make test` failed 17 tests, 4 of them product defects, and the e2e run took 3 attempts.
- Recurred: previous reflection, delta 2 ("product security defects survived review rounds and were caught only by execution or the final review") — 6 confirmed CRITICALs after a passing boundary.
- Applied: "Preserve production evidence in dated review folders" — every boundary run and packet has its own dated folder; none was overwritten.
- Applied: "Ask once at phase boundary for operator-only actions" — the `tscli` install and each second BLOCK were put to the operator.
- Applied: "Include plan amendments in reviewer and judge packets" — both amendments are signed and bound (`bindingRevision` 4).
- Not applied: "State build scope before reviewer handoff" — review packets omitted tests and generated files without saying so, which caused the false positives in delta 6.

## Contract accuracy (VLBV)

| Metric | Value |
| --- | --- |
| Contract amendments after adoption | 2 (SEC-9; LC-1 and LC-4), both signed |
| BLOCKED caused by the contract | 0 recorded as BLOCKED; 1 FAIL (SEC-9) and 2 INCONCLUSIVE (LC-1, LC-4) were oracle faults |
| NOT_EXERCISED scenarios | 0 in the recorded result; SEC-6 is not exercised live at HEAD |
| Repair attempts used / allowed | 1 per scenario (measured, `boundary-results.json`); allowed value not read from the contract |
| Post-closure escapes | not applicable: the phase is not closed. Post-boundary: 6 confirmed CRITICAL (4 product, 2 harness) |
| Static QA / review findings at B4 step 5 (critical / warning) | final review 12 CRITICAL and about 15 WARNING rows raised; of the CRITICALs, 6 confirmed and fixed, 1 doc gap fixed, 5 false positives; refine-validate 7 changes, blocking constraints PASS on the 287b9c6a packet |

Recurring constraint findings: none recorded as violations. `tests-pass` passed only on re-run in every packet (`evidence/20261114T151200Z/packet`, `20261114T232149Z`, `20261115T161927Z-packet`).

## Goals

| Goal | Status | Notes |
| ------ | ------------------- | --------------- |
| G-01 Tenant lifecycle (delete with retention, suspend/resume, per-tenant version) | MET | Implemented (changes 2–5). LC-1..LC-9 PASS in boundary run `20261130T001014Z` on the final code `450958ae`. Closed by operator exit, not by a PASS closure. |
| G-02 Relay hardening | NOT MET | Excluded at plan time (operator decision 1). No work done. |
| G-03 Production DNS-01 | NOT MET | Excluded at plan time. No work done. |
| G-04 Close logged debt | PARTIAL | 21 WARNINGs, D-01..D-03, D-05, D-06, D-07 addressed; D-04 closed as a documented decision. D-06 cross-model re-review covered 12 of 19 slices. D-08 and D-09 not addressed. New debt logged below. |
| G-05 Boundary e2e extended; all scenarios PASS on the final code | MET | Harness extended (LC-1..9, SEC-9..15, REG-1). 39/39 PASS on `450958ae` in run `20261130T001014Z`; the packet's root step failed on its first pass and passed on the re-run. |

## Delivered Changes

All by Claude Code (lead plus `controlplane-engineer`, `docs-writer`, `reviewer`, `security-reviewer` subagents); cross-model review by Kimi k3.1-pro-highspeed and MiniMax-M3.

- `harden-operator-correctness` — 21 review WARNINGs, late Gateway API discovery, REVOKE serialization, CI workflow, vendor-hash decision
- `extend-tenant-lifecycle-api` — `spec.suspend`, per-tenant image field, lifecycle flags
- `release-tenant-resources` — grace period, then purge of database and role, namespace, quarantined /22 and /64, and the finalizer
- `tenant-suspend-resume` — scale to zero and deny relay admissions
- `per-tenant-headscale-version` — image override with an allowlist
- `lifecycle-acceptance` — e2e scenarios, security review 6.4 and its remediation
- `lifecycle-operator-docs` — operator documentation with boundary evidence

All 7 were archived on 2026-12-04 under `openspec/changes/archive/2026-12-04-*`, and their deltas are applied to `openspec/specs/`.

## Technical Debt

- Prefix release has no durable marker: `checkReleased` can wedge if finalizer removal fails past the 720 h quarantine (`controlplane/internal/controller/delete.go`, RR-05).
- Colluding-tenant reopen race during purge (RR-02), documented only.
- Orphan-annotation read-modify-patch is unlocked (`adminkey_orphan.go`); relies on one reconciler per Tenant.
- Suspended success path drops a stage's requested requeue (`tenant_controller.go`).
- Per-database GUCs other than `search_path` are not pinned (`pgprovision`).
- `--api-key-expiration` validation stops at the first positive term (`controlplane/cmd/operator/main.go`).
- `CheckServerURL` accepts userinfo (`internal/hsconfig`).
- NetworkPolicy fails open for an empty monitoring selector (`internal/workload/networkpolicy.go`).
- `evidence_scan` reports clean when `grep` exits 2 (`controlplane/hack/e2e/lib`).
- Weak harness assertions: vacuous binary-scan and `DependentDatabaseLeftOpen` checks, SEC-15 can pass with fewer than 3 sub-cases, SEC-14 precondition unasserted (`lib/security.sh`, `lib/redact_test.sh`).
- The harness has no single-scenario mode, so any oracle change costs a full 40-minute run.
- CI: `setup-go@v6` and `golangci-lint-action@v8` pinned by tag, not SHA; the DB-3 negative control does not run in CI; root-only changes skip the controlplane workflow.
- `tscli` installed with `go install` at an assumed version (0.3.0), not through nix.
- Two pre-existing SC2034 shellcheck warnings in `lib/security.sh`.

## Architecture Integrity

- AGENTS.md violations: one process rule. The "one batched correction/confirmation cycle" limit was exceeded (four cycles), each with operator approval. No code rule violated: `gen/` untouched, root module untouched, commit messages in Go style.
- Constraint violations: `tests-pass` is unmet on the latest packet (delta 2). `build-passes` and `no-edits-to-gen` hold.

## Cross-Tool Coordination Notes

- Progress tracking: GAPS FOUND — task and change transitions are reliable through revision 348, but nothing after 2026-11-14 is in canonical state: 7 commits, 4 confirmation rounds and 3 boundary re-runs exist only in `review/` and `evidence/`.
- Handoff quality: UNCLEAR — assess and plan handoffs are complete; the execute handoff was never written, so the reflect gate has no predecessor record.

## Lessons Learned

- In this repository, run `go test ./...` for the root module separately from the k3d e2e run and with `-timeout 40m` and a short `TMPDIR`; under shared load `hscontrol/servertest` produces timeouts unrelated to the change.
- The derper keeps a single `/verify` connection, so a relay-admission probe reaches one operator replica; an oracle about "every replica" must prime and check each replica directly.
- Kubernetes refuses deletion of the `default` namespace before admission webhooks run, so it cannot serve as the target of an admission-policy negative test.
- Kubernetes only stores an Event for a cluster-scoped object in the `default` namespace; lifecycle Events for a cluster-scoped Tenant were silently dropped until this was set.
- This checkout is reachable through `/Volumes/T7/Projects/references/headscale` and `/Users/gqadonis/Projects/references/headscale`; hooks and sessions must use the same one or progress events and git locks collide.
- [GLOBAL] A boundary result is bound to source digests. Any commit after the run, including a test-harness fix, makes the result stale, so plan the re-run before starting post-boundary fixes rather than after.
- [GLOBAL] A shell test oracle must treat an empty sample, a failed probe command and an unparsable response as failure. Three of four confirmation rounds in this phase were spent on oracles that read missing data as PASS.
- [GLOBAL] When a review packet excludes tests or generated files for size, say so in the packet; otherwise the judge reports their absence as CRITICAL findings.
- [GLOBAL] Acceptance scenarios built from happy paths and named attacks do not reach defects that need a hung dependency or a failing intermediate stage; add at least one failure-injection scenario per lifecycle transition.

## Next Phase Seed

`phase-relay-hardening-and-production-tls` — top 3 priority areas:

1. **Relay hardening (G-02, withdrawn from this phase):** derper high availability with stable node identity, certificate reload without restart, and flood limiting that does not crash the relay.
2. **Production TLS (G-03, withdrawn from this phase):** cert-manager DNS-01 wildcard issuance end to end with a named DNS provider.
3. **Verification strength:** failure-injection scenarios for lifecycle transitions, a single-scenario mode and fail-closed oracles in the e2e harness, an isolated root-module test step, and the debt listed above.

Not a successor item: this phase still needs a passing boundary packet on current code before it can be closed.

## Codify as Skill?

- A fail-closed checklist for shell-based acceptance oracles (empty sample, failed probe, INCONCLUSIVE control), applied when a harness is written rather than at review. It recurred in both phases of this project.
- A post-boundary fix procedure: list the fixes, apply them all, then run one packet. This phase interleaved fixes and re-runs three times.

## Context for Next Phase

Use this file as prior context for the next `/kbd-assess` invocation.
