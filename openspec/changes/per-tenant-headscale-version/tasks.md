# Tasks: per-tenant-headscale-version

Model assignments: see `.kbd-orchestrator/phases/tenant-lifecycle-hardening/plan.md` → Task model assignments, rows `tenant-lifecycle-hardening | per-tenant-headscale-version | <task id>`. Every task is owned by controlplane-engineer. Acceptance criteria are in design.md → Task ownership and acceptance.

## 5. Per-tenant headscale image

- [x] 5.1 Image override. Owner: controlplane-engineer
  - The Deployment image is `spec.headscaleImage` if set, otherwise the operator default, with `workload.ValidateImage` applied to both.
  - `status.headscaleImage` is set only after the rollout completes (`observedGeneration` and `updatedReplicas == availableReplicas == 1`).
  - The condition `InstanceReady` reason `Upgrading` is used during the rollout.
  - Clearing the field returns to the default.
  - Tests: override applied to one tenant only, observed image after rollout, default fallback.
