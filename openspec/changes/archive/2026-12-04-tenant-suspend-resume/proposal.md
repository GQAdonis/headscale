# Proposal: tenant-suspend-resume

## Why

There is no stop switch for a tenant. The operator converges the Deployment back to one replica, so it reverts a manual scale-down. Operator decision 4 (2026-11-14) defines suspend as "scale to 0 and deny the relay". Resume must bring the tenant back with the same keys and nodes (G-01, V-2).

## What Changes

- **Suspend** (`spec.suspend: true`):
  - Deployment replicas go to 0, with `Suspended=True` and `Ready=False/Suspended`.
  - The admin-key and pre-auth stages are skipped and not marked failed. No keys are rotated or minted while suspended.
- **Resume** (`spec.suspend: false`):
  - One replica is restored, with the same PVC.
  - Once the instance is Ready, the key stages run normally under the existing rotation rules, without minting new keys.
- **Delete takes precedence.** Once `deletionTimestamp` is set, `spec.suspend` is ignored, and a deleting Tenant stays at 0 replicas.
- The relay deny for a suspended tenant comes from the eligibility filter in `release-tenant-resources` (3.4).

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `tenant-instance`: ADDED "Suspend and resume".

## Impact

- Code: `controlplane/internal/controller` (stage ordering), `controlplane/internal/workload` (replica count).
- **Accepted consequence:** a suspended tenant's clients lose the control plane and new relay admissions. Established peer-to-peer WireGuard paths between its own nodes may persist until key expiry or netmap staleness.
- **No headscale core change.**
- Depends on: `release-tenant-resources`, for the shared eligibility filter and the controller stage ordering.
- Scenario owned: LC-4 (task 4.1).
