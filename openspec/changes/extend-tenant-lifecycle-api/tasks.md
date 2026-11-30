# Tasks: extend-tenant-lifecycle-api

Model assignments: see `.kbd-orchestrator/phases/tenant-lifecycle-hardening/plan.md` → Task model assignments, rows `tenant-lifecycle-hardening | extend-tenant-lifecycle-api | <task id>`. Every task is owned by controlplane-engineer. Acceptance criteria are in design.md → Task ownership and acceptance.

## 2. Extend the Tenant lifecycle API

- [x] 2.1 Spec, status and flags. Owner: controlplane-engineer
  - `spec.suspend` (bool, default false).
  - `spec.headscaleImage` (optional string; CEL requires the form `<repo>[:tag]@sha256:<64 hex>`).
  - Status: `purgeAfter` (time); `headscaleImage` (observed); conditions `Suspended` and `Deleting`, with reasons `GracePeriod`, `Purging`, `PurgeFailed`; `Ready` reason `Suspended`.
  - Flags: `--deletion-grace-period`: default `168h`, must be > 0; `--prefix-quarantine`: default `720h`, must be ≥ 0.
  - Regenerate the CRD and deepcopy.
- [x] 2.2 Tests. Owner: controlplane-engineer
  - envtest for the CEL acceptance and rejection of `headscaleImage` (tag-only, malformed digest, valid);
  - unit tests for flag validation: `--deletion-grace-period` refuses 0 and negative values; `--prefix-quarantine` refuses negative values and **accepts 0** (no quarantine).
