# Final cross-model review: triage

Run: `run-final-review.sh` (base 7f83cd05..71d0cd18, tests excluded from the
packets, MAX 45000 bytes of diff per slice). Judge: Kimi k3.1-pro-highspeed,
with MiniMax-M3 as the fallback.

## Coverage

| Pass | Slices with a verdict | Judge |
|---|---|---|
| First pass (`run.log`) | 2 of 19 | Kimi k3.1-pro-highspeed |
| Retry 1 (`retry.log`) | 10 more (12 of 19) | Kimi; `e2e-harness-4` by MiniMax-M3 |
| Retry 2 (`retry2.log`) | 0: all 7 failed again (Kimi 524, unusable output) | none |
| Fallback | the 7 remaining slices | harness-native, see below |

Dispatch failures were Kimi 524s or `JUDGE_MODEL_COLLISION` (Kimi reported
unavailable), and MiniMax output that was not shape-valid findings JSON.
After two failed cross-model attempts the operator chose the harness-native
fallback (2026-11-15) for `e2e-harness-3`, `e2e-harness-5`, `ipam-1`,
`pgprovision-1`, `pgprovision-2`, `verify-1` and
`workload-hsconfig-podexec-1`.

## Findings

| Slice | Severity | Finding | Disposition |
|---|---|---|---|
| controller-delete-1 | CRITICAL | One-pass purge (namespace absent or not owned) removes the finalizer without persisting the `Deleting` condition and its "skipped: not owned" notes. | **Confirmed.** `finalize` set the condition in memory only. `reconcileDelete` returns early on `finalized`. **Fixed in 3920be70:** `finalize` writes status before removing the finalizer. Test `TestDeleteOnePassPurgeRecordsSkipsInCondition` fails without the fix and passes with it. |
| controller-delete-1 | WARNING | A prefix release has no durable marker. If finalizer removal keeps failing past the quarantine (720h), `checkReleased` wedges. | **Accepted residual**, identical to RR-05 (documented). It needs finalizer removal to fail continuously for 30 days, and that condition is reported on the Tenant throughout. Not fixed in this phase. |
| controller-delete-2 | CRITICAL | The namespace-delete guard accepted any rule naming `namespaces` and `DELETE`, even one narrowed by apiGroups, apiVersions, scope or resourceNames. | **Confirmed.** This is the R-03 residual. **Fixed in 3920be70:** `ruleCoversNamespaceDelete` requires the core group, `v1`, `namespaces`, `DELETE` (or `*`), cluster/all scope and no resourceNames. Negative tests for each kind of narrowing, plus a wildcard positive test. |
| controller-delete-2 | WARNING | No tests accompany the guard, login revocation or grace clock. | **False positive.** `*_test.go` was excluded from the packets. `delete_hardening_test.go` covers each guard narrowing and read failure, DisableLogin, and the boundaries of purgeAfterFor. |
| controller-rest-1 | CRITICAL | A hung key expiry consumed the shared cleanup context, so recording the orphan on the namespace could not succeed. | **Confirmed. Fixed in e6316b87:** expiry and record each get their own `orphanCleanupTimeout` context. `TestEnsureAdminKey_HungExpiryStillRecordedOnNamespace` fails without the fix. |
| controller-rest-1 | WARNING | The orphan annotation read-modify-merge-patch is unlocked. | **Accepted residual.** Writes to one Tenant's namespace are serialized by the single reconciler per Tenant (leader election, one worker per key), and a lost id is re-recorded on the next mint failure. |
| controller-rest-1 | WARNING | No tests for recovery, rollout, suspend or late discovery. | **False positive** (tests excluded from the packet): adminkey_recovery_test.go, image_test.go, suspend_test.go and the late-discovery envtest. |
| controller-rest-2 | CRITICAL | A suspended Tenant with a failing stage reported the stage reason instead of Ready=False/Suspended. | **Confirmed. Fixed in 3d26fee8** (plus a docs clause). `TestSuspendScalesDownWhenEarlierStageFails` asserts ReasonSuspended. |
| controller-rest-2 | WARNING | The suspended success path drops a stage's requested requeue. | **Accepted.** While suspended the instance is at 0 replicas; the Tenant is re-reconciled on any change, and resume runs every stage again. |
| cmd-api-1 | CRITICAL | API changes without regenerated CRD and DeepCopy. | **False positive (packet artefact):** `zz_generated*` and `deploy/base/crd/**` were excluded from the packets. Both are regenerated (71d0cd18, c3b08909, e4f71cb6), and `make verify-generated` is part of the boundary `cp` step. |
| cmd-api-1, d06-cmd-1, d06-workload-hsconfig-1/2 | WARNING | No tests for the new behaviour. | **False positive** (tests excluded from the packets). |
| d06-cmd-1 | WARNING | API-key expiration validation stops at the first positive term (main.go:289). | **Logged debt (previous-phase code, D-06 re-review).** Not lifecycle scope; carried to the next phase. |
| d06-workload-hsconfig-1 | WARNING | CheckServerURL accepts userinfo. | **Logged debt (previous-phase code).** server_url is operator-supplied, not tenant-supplied. Carried forward. |
| d06-workload-hsconfig-2 | WARNING | NetworkPolicies fails open for an empty monitoring selector. | **Logged debt (previous-phase code).** The operator flag validation rejects an empty selector at start-up. Carried forward for defence in depth. |
| deploy-ci-1 | WARNING | CI does not exercise the DB-3 broken-fixture negative control, and root-only changes skip the controlplane workflow. | **Accepted.** DB-3's negative control runs in the boundary packet (step 4-actionlint). The path filter is deliberate (upstream PR hygiene). Carried forward. |
| e2e-harness-1 | CRITICAL | The lifecycle harness is documented but not wired. | **False positive (slicing):** `lib/lifecycle.sh` and `lib/purge_tamper.sh` are sourced by `run.sh` (lines 63-66) and lie in other slices. The boundary run executes LC-1..LC-9 and SEC-9..SEC-15. |
| e2e-harness-1 | CRITICAL | DB-1..DB-3 are excluded from the harness evidence. | **False positive:** per the contract, DB-1..DB-3 are separate packet commands, combined with e2e.json into `boundary-results.json`. |
| e2e-harness-1 | CRITICAL | The LC-5 oracle does not require the clients to come back online. | **Doc gap, fixed in c81a2d64:** the README row now says return online and keep id, keys and IPs. The harness already asserted it. |
| e2e-harness-2 | CRITICAL | No LC/SEC/DB oracles in this slice. | **False positive (slicing)**, as for e2e-harness-1. |
| e2e-harness-2 | CRITICAL | delete_tenant treated any get failure as absence. | **Confirmed. Fixed in c81a2d64** (tenant_absent), then tightened in 824f797a (`--ignore-not-found`, after fix-delta-2's WARNING). |
| e2e-harness-2 | CRITICAL | An oracle PASS with a non-PASS control was not always FAIL. | **Confirmed. Fixed in c81a2d64; completed in 824f797a** (`combine_verdict`, every non-PASS control is FAIL; unit cases in redact_test.sh). |
| e2e-harness-2 | WARNING | evidence_scan can report clean when grep fails. | **Logged harness debt.** grep exit 2 is not distinguished from 1. Carried forward. |
| e2e-harness-4 | CRITICAL | SEC-7's control uses an unassigned `v_ok`. | **False positive (slicing):** `v_ok` is assigned at security.sh:1290-1292 before `part SEC-7 negativeControl` (line 1294). SEC-7 PASS in every boundary run. |
| e2e-harness-4 | WARNING | Vacuous binary-scan assertions in redact_test.sh; vacuous DependentDatabaseLeftOpen assertion; SEC-15 can PASS with fewer than 3 sub-cases after a STOP; SEC-14 precondition not asserted; SEC-14 control matched by substring; delete_tenant comment. | **Logged harness debt** (test-strength, no product effect). Carried to the next phase. |
| e2e-harness-4 | SUGGESTION | purge_tamper.sh not sourced; db_count/role_count and BRAVO_ADMIN undefined. | **False positive (slicing):** sourced at run.sh:66; helpers in lifecycle.sh:58-59; BRAVO_ADMIN set in bringup.sh:552. |

## Confirmation cycles

Each fix delta is reviewed cross-model with tests included, and the full
boundary packet is re-run into a new dated evidence folder (contract re-run
rule).

| Delta | Commits | Judge verdict | Outcome |
|---|---|---|---|
| fix-delta | 71d0cd18..3920be70 | Kimi PASS, 0 findings | Boundary re-run 1 (20261114T232149Z): root step rc=1 (`TestPolicyChanges` 10s timeout under load, 5/5 PASS on re-run, root module unchanged: flake), and e2e refused the non-empty folder (packet logs moved to a `-packet` sibling). Re-run 2: SEC-6 FAIL (restart snapshot raced a terminating pod), harness fixed in 9d0b5cb5. |
| fix-delta-2 | 3920be70..c81a2d64 | Kimi **BLOCK**, 1 CRITICAL + 2 WARNING | Second BLOCK escalated to the operator (2026-11-15), who chose to fix all three and re-run. Boundary re-run 3 on c81a2d64 (20261115T005252Z): every step rc=0, e2e 36/36 PASS, kept as reference. |
| fix-delta-3 | c81a2d64..824f797a | pending | `combine_verdict`, `tenant_absent --ignore-not-found`, per-pod `restarts_stable`. Boundary re-run 4 on 824f797a is pending. |

fix-delta-2 findings and dispositions:

| Severity | Finding | Disposition |
|---|---|---|
| CRITICAL | Oracle PASS with control INCONCLUSIVE is recorded INCONCLUSIVE, not FAIL. | **Fixed in 824f797a.** It was latent: no control records INCONCLUSIVE. |
| WARNING | tenant_absent matches "NotFound" anywhere in kubectl output. | **Fixed in 824f797a** (`--ignore-not-found`, rc plus empty output). |
| WARNING | SEC-6 drops restarts and OOM kills of terminating current pods. | **Fixed in 824f797a:** snapshots keep all pods; `restarts_stable` compares per pod and ignores only pods that are gone. |
