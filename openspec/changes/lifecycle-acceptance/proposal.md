# Proposal: lifecycle-acceptance

## Why

Delete, suspend and upgrade add destructive and admission-sensitive state transitions. In the previous phase, CEL and concurrency defects survived three review rounds and were found only by execution. Unit and envtest results are supporting evidence only. Lifecycle acceptance has to go through `kubectl delete tenant` and `kubectl patch tenant` against the running operator (G-05), in the same run as every earlier scenario.

The harness's teardown and its SEC-7 restore currently assume that deletion is blocked (re-review NB2), so they must change with real deletion. The threat model also has no lifecycle section.

## What Changes

- **Threat model (6.1):** `threat-model.md` gets a §lifecycle section covering:
  - the destructive purge (DROP as superuser, namespace delete RBAC);
  - prefix reuse;
  - `spec.headscaleImage` as code execution in the tenant namespace with the tenant's DB credential;
  - suspend and the relay;
  - grace-period data exposure.
- **Harness (6.2):**
  - scenarios LC-1..LC-7, SEC-9 and DB-1..DB-3;
  - a second headscale image built from this tree with a distinct build label, for LC-5;
  - e2e operator flags `--deletion-grace-period=90s` and `--prefix-quarantine=720h`;
  - cleanup and SEC-7 restore rewritten for real deletion, with NB2 re-verified;
  - an overall verdict that requires every scenario to PASS (REG-1: SC-1..SC-11 and SEC-1..SEC-8 in the same run).
- **Security review (6.3):** of the complete implementation, with findings in `review-lifecycle.md`.
- **Remediation (6.4):** fixes for blocking findings, followed by a re-review.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `tenant-isolation-acceptance`:
  - MODIFIED "Harness topology and bring-up": teardown and SEC-7 restore use real deletion.
  - MODIFIED "Evidence record": the final evidence run must cover every scenario.
  - MODIFIED "Threat model": lifecycle areas.
  - ADDED scenario requirements LC-1..LC-7, SEC-9, DB-1..DB-3 and REG-1.

## Impact

- Code: `controlplane/hack/e2e/**`, the e2e overlay, and `.agent-team/findings/security/` (`threat-model.md`, `review-lifecycle.md`).
- **Evidence** goes to `.kbd-orchestrator/phases/tenant-lifecycle-hardening/evidence/<UTC stamp>/` and never touches `multi-tenant-control-plane/evidence/20261113T080854Z`.
- **No headscale core change.**
- Depends on: changes 1–5. 6.1 may start once change 3 is written. 6.3 runs only after the complete implementation.
- Scenario owned: REG-1 (task 6.2).
