# Design: lifecycle-acceptance

## Context

See proposal.md.
- **Harness:** `controlplane/hack/e2e/` (`run.sh`, `lib/{bringup,scenarios,security,common}.sh`, `assert/`) runs SC-1..SC-11 and SEC-1..SEC-8 on k3d 5.9.0 and k3s 1.35 under OrbStack, and writes one JSON evidence file per run.
- **Cleanup today:** SEC-7 restore and cleanup leave Tenants in place because deletion was blocked (NB2).
- **Contract:** the plan's scenario table (`.kbd-orchestrator/phases/tenant-lifecycle-hardening/plan.md` → Contract binding) is the adopted oracle text. The spec delta restates it, and the plan wins if they differ.

## Goals / Non-Goals

**Goals:**
- Every lifecycle scenario is proved through the running operator, each with a negative control.
- One final run covers every scenario.
- The harness's own teardown is correct now that deletion is real.

**Non-Goals:**
- Relay HA, reload or flood scenarios (G-02).
- Production DNS-01 (G-03).
- A CI run of the e2e harness on GitHub.

## Decisions

1. **Tenant roster.**
   - **alpha, bravo:** the SC/SEC tenants. They also serve LC-4 (suspend alpha) and LC-5 (upgrade bravo).
   - **gamma:** created for LC-1, LC-2 and LC-3. It has one joined client, gamma-c1, so that a *registered* key exists.
   - **delta:** created after gamma's purge, for LC-3.
   - **epsilon:** LC-6.
   - **zeta:** LC-7.

   Lifecycle scenarios run after SC-1..SC-11 and SEC-1..SEC-8, so the earlier scenarios see the same topology as last phase. REG-1 asserts both sets in one run.
2. **Operator flags.**
   - `--deletion-grace-period=90s`, so the run completes in bounded time.
   - `--prefix-quarantine=720h`, so quarantine is in force throughout the run.
   - Two operator replicas, as in production, needed for LC-7.
3. **Registered-key relay probes (LC-1, LC-4).** `derpprobe` uses the private node key of a client that is registered and online:
   - before the transition, it must be admitted, with a `verify decision=admit` log for that key;
   - after the transition, the same key must be refused, with the specific deny reason and its counter increased;
   - a live tenant's key (bravo-c1) is the control.

   Using an unregistered key would pass without the eligibility filter, and so would prove nothing.
4. **LC-3 slot proof.** Immediately before creating delta, the harness computes from the ledger the lowest IPv4 and IPv6 slots that are neither allocated nor quarantined. It also asserts that gamma's quarantined `/22` and `/64` lie below those slots, so ignoring quarantine would hand gamma's slots to delta. The `go test` control (quarantine 0 reuses gamma's slots) shows the check can detect reuse.
5. **LC-6 fault injection.** The harness blocks operator→Postgres egress with a NetworkPolicy patch before `purgeAfter`, asserts the `PurgeFailed` state, and then restores egress. The restored half is the control.
6. **LC-7 gating.** The harness kills the leader pod only after it observes partial purge progress: `hs_zeta` dropped while `tenant-zeta` exists or is Terminating. It records the leader identity before and after, and the purge step at kill time. If the kill did not land mid-purge, the attempt is INCONCLUSIVE and retried within the repair budget. It is never PASS. The envtest control is two reconcilers giving one record, and with the guard disabled, a detected duplicate.
7. **Real-deletion teardown and SEC-7 restore.** Cleanup deletes Tenants through the operator with `kubectl delete tenant` and waits for them to disappear. It never edits finalizers.
   - **SEC-7 restore:** deletes `sec7c` (purged: `hs_sec7c` is gone) and `sec7f`. The foreign `hs_sec7f` database and role must still exist afterwards, skipped as not owned, until the harness removes its own fixture.
   - **NB2:** re-verified. The harness never deletes data it did not create or that the operator does not own.
8. **Second headscale image (LC-5).** The second image is built from this tree, unmodified, with a distinct build label, so it has a different digest. It is imported into k3d and its digest recorded as a freshness key.
9. **Evidence.**
   - **Location:** `.kbd-orchestrator/phases/tenant-lifecycle-hardening/evidence/<UTC stamp>/e2e.json`.
   - **Per scenario:** oracle result, control result and status.
   - **Run level:** freshness keys and the overall verdict.
   - **Overall PASS** only if every scenario passes: SC-1..SC-11, SEC-1..SEC-9, LC-1..LC-7, DB-1..DB-3. A per-scenario run is not sufficient.
   - **Preservation:** earlier evidence folders are never rewritten.
10. **Review sequencing.**
    - 6.1 may start once change 3 is written.
    - 6.3 runs only on the complete implementation, changes 1–5 plus 6.2.
    - 6.4 fixes blocking findings, then re-review.
    - The single boundary run starts only after 6.4 and its re-review.
    - 6.1 and 6.3 run as security-reviewer, read-only, in a separate context. The lead saves the output.

## Task ownership and acceptance

| Task | Role | Accepted when |
|---|---|---|
| 6.1 | security-reviewer | tenant-isolation-acceptance MODIFIED "Threat model" (lifecycle coverage scenario) |
| 6.2 | controlplane-engineer | ADDED LC-1..LC-7, SEC-9, DB-1..DB-3 and REG-1 requirements each implemented with oracle and control; MODIFIED "Harness topology and bring-up" and "Evidence record" |
| 6.3 | security-reviewer | "Security review closure": findings with severity recorded in `review-lifecycle.md` |
| 6.4 | controlplane-engineer | Every blocking finding has fix evidence; the re-review leaves zero open blocking findings |

There is no core-engineer task.

## Risks / Trade-offs

- [LC-7 timing is flaky] → The kill is gated on observed state, a miss is INCONCLUSIVE rather than PASS, and retries are bounded by the repair budget.
- [The 90 s grace lengthens the run] → Deletes are staggered, and the run fits the 900-minute budget.
- [Harness bugs hide product bugs] → Every oracle has a negative control. The final cross-model diff review includes `controlplane/hack/e2e/**`.

## Migration Plan

Not applicable: test and harness only. Previous evidence is preserved untouched.
