# Design: per-tenant-headscale-version

## Context

See proposal.md.
- `--headscale-image` is required and must be digest-pinned. `workload.ValidateImage` enforces that.
- The tenant Deployment has one replica with the Recreate strategy, and a PVC holding the noise key.
- Headscale runs its database migrations at start, and they are forward-only (AGENTS.md "Database Migration Rules").

## Goals / Non-Goals

**Goals:**
- One tenant can run a different, digest-pinned headscale build.
- Only that tenant restarts.
- The observed image is reported only once it is actually running.

**Non-Goals:**
- Rollback.
- Canary or ordered fleet rollout.
- Backup before upgrade (excluded from this phase).
- Rolling update with zero downtime: the noise key and database are single-writer.

## Decisions

1. **Image resolution.** `image = spec.headscaleImage` if non-empty, else `--headscale-image`. Both pass `workload.ValidateImage` at reconcile time. If the value fails, the instance stage reports `ConfigInvalid` and the Deployment is left unchanged. This is defense in depth behind the CEL rule from change 2.
2. **Observed image.**
   - **When it is set:** `status.headscaleImage` is written only when the Deployment's `status.observedGeneration ≥ metadata.generation` and `updatedReplicas == availableReplicas == 1`.
   - **During the rollout:** `InstanceReady=False` with reason `Upgrading`, and `status.headscaleImage` keeps the previous value.
   - **Why:** reporting the spec value early would claim an upgrade that could still fail (for example, on a migration).
3. **Isolation of the change.** Only the Deployment's pod template image depends on `spec.headscaleImage`, so other tenants' Deployments are never touched. LC-5 checks that alpha's pod UID and image are unchanged.
4. **Clearing the field** re-renders with the operator default, which is itself a rollout reported as above.
5. **Interaction with suspend and delete.** While suspended or deleting, replicas are 0, so no rollout completes and `status.headscaleImage` keeps its value until the tenant resumes. The precedence rules from changes 3 and 4 are unchanged.
6. **Roll forward only.** Setting an older image after a migrating upgrade is not blocked by the operator, which cannot know the migration state. It is documented as unsupported (7.1), with forward-only migrations as the reason.

## Task ownership and acceptance

| Task | Role | Accepted when |
|---|---|---|
| 5.1 | controlplane-engineer | tenant-instance "Per-tenant headscale image" (all scenarios, LC-5 oracle). Tests: override applied to one tenant only, observed image after rollout, default fallback |

There is no core-engineer task. The second headscale build used by LC-5 is built from this tree, unmodified, with a distinct build label (task 6.2).

## Risks / Trade-offs

- [The new image fails its migration] → The rollout never completes. `InstanceReady=False/Upgrading` persists, and `status.headscaleImage` keeps the old value. Recovery is roll forward to a fixed build.
- [The image is a code-execution vector] → Only cluster admins can edit Tenants. The threat model (6.1) records it.

## Migration Plan

Additive. Tenants without the field keep the operator default. Rollback of the operator is safe. A rollback of a tenant's image after migrations is not.
