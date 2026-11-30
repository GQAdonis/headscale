# Tasks: lifecycle-acceptance

Model assignments: see `.kbd-orchestrator/phases/tenant-lifecycle-hardening/plan.md` → Task model assignments, rows `tenant-lifecycle-hardening | lifecycle-acceptance | <task id>`. Owners: 6.1 and 6.3 security-reviewer (read-only; the lead saves its output); 6.2 and 6.4 controlplane-engineer. Acceptance criteria are in design.md → Task ownership and acceptance.

## 6. Lifecycle acceptance

- [x] 6.1 Threat-model update (`threat-model.md` §lifecycle). Owner: security-reviewer
  - the destructive purge (DROP as superuser, namespace delete RBAC);
  - prefix reuse;
  - `spec.headscaleImage` as code execution, inside the tenant namespace, with the tenant's DB credential (only cluster admins edit Tenants);
  - suspend and relay;
  - the grace-period data exposure.
- [x] 6.2 Harness. Owner: controlplane-engineer
  - scenarios LC-1..LC-7, SEC-9 and DB-1..DB-3;
  - a second headscale image built from this tree with a distinct build label (a different digest), for LC-5;
  - the e2e operator flags `--deletion-grace-period=90s` and `--prefix-quarantine=720h`;
  - cleanup and SEC-7 restore rewritten for real deletion, with NB2 re-verified;
  - the overall verdict requires every scenario to PASS.
- [x] 6.3 Security review of the complete implementation (findings → `review-lifecycle.md`). Owner: security-reviewer
- [x] 6.4 Remediation of blocking findings, and a re-review. Owner: controlplane-engineer
