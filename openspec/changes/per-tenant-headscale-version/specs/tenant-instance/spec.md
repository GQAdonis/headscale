# Spec Delta: tenant-instance

## ADDED Requirements

### Requirement: Per-tenant headscale image
The system SHALL run a tenant's instance with `spec.headscaleImage` when set, otherwise with the operator's default image, and MUST change no other tenant's workload. It SHALL report `InstanceReady=False` reason `Upgrading` during the rollout, and set `status.headscaleImage` only once the new image is running.

#### Scenario: Per-tenant upgrade rolls forward (LC-5 oracle)
- **WHEN** `spec.headscaleImage` on bravo is set to the second build's digest
- **THEN** only tenant-bravo's Deployment image changes, `status.headscaleImage` reports that digest after the rollout completes, bravo-c1 and bravo-c2 return online with the same node IDs, and alpha's headscale pod UID and image are unchanged

#### Scenario: Status not reported before rollout completes
- **WHEN** bravo's new image has been set but its pod is not yet available
- **THEN** `InstanceReady` is `False` with reason `Upgrading` and `status.headscaleImage` still holds the previous image

#### Scenario: Default fallback
- **WHEN** `spec.headscaleImage` is cleared on bravo
- **THEN** bravo's Deployment returns to the operator's `--headscale-image`, and `status.headscaleImage` reports it after the rollout
