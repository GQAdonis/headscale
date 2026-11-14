# Proposal: per-tenant-headscale-version

## Why

The headscale image is one operator-wide flag, `--headscale-image`. Changing it restarts every tenant at once, and no single tenant can be upgraded or held back. Operator decision 5 (2026-11-14) sets the model: an optional, digest-pinned `spec.headscaleImage` per tenant, rolled forward only, restarting only that tenant (G-01, V-3).

## What Changes

- **Image selection:** the tenant Deployment uses `spec.headscaleImage` if it is set, otherwise the operator's `--headscale-image`. `workload.ValidateImage` is applied to both.
- **Observed image:** `status.headscaleImage` is set only after the rollout completes, meaning `observedGeneration` is current and `updatedReplicas == availableReplicas == 1`.
- **During the rollout:** `InstanceReady` reports reason `Upgrading`.
- **Clearing the field** returns the tenant to the operator default.
- **Rollback after headscale migrations is unsupported** and documented as such. Headscale migrations are forward-only.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `tenant-instance`: ADDED "Per-tenant headscale image".

## Impact

- Code: `controlplane/internal/controller`, `controlplane/internal/workload` (Deployment image).
- **Downtime:** the instance uses the Recreate strategy with one replica, so an upgrade is a short outage for that tenant only.
- **Code execution:** `spec.headscaleImage` runs code in the tenant namespace with the tenant's database credential. Only cluster admins can edit Tenants. Covered in threat-model task 6.1.
- **No headscale core change.**
- Depends on: `extend-tenant-lifecycle-api`. Sequenced after `tenant-suspend-resume` to avoid merge contention on `stages.go`.
- Scenario owned: LC-5 (task 5.1).
