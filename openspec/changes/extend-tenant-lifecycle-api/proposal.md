# Proposal: extend-tenant-lifecycle-api

## Why

`TenantSpec` is an empty struct, so an administrator cannot express "suspend this tenant" or "run this headscale version for this tenant". The operator has no settings for how long a deleted tenant's data is kept, or how long its address prefixes stay quarantined. Every lifecycle change in this phase (delete, suspend, upgrade; goal G-01) needs these API fields and flags first. Operator decisions 2–5 (2026-11-14) fix their semantics.

## What Changes

- **Spec fields:**
  - `spec.suspend` (bool, default `false`).
  - `spec.headscaleImage` (optional string). A CEL rule requires the form `<repo>[:tag]@sha256:<64 hex>`.
- **Status fields:**
  - `status.purgeAfter` (time);
  - `status.headscaleImage` (the observed image);
  - conditions `Suspended` and `Deleting`, with reasons `GracePeriod`, `Purging` and `PurgeFailed`;
  - `Ready` reason `Suspended`.
- **Operator flags:**
  - `--deletion-grace-period`: default `168h`, must be > 0.
  - `--prefix-quarantine`: default `720h`, must be ≥ 0. `0` means no quarantine.
- The CRD and deepcopy code are regenerated.
- **Tests:**
  - envtest for CEL acceptance and rejection of `headscaleImage`;
  - unit tests for flag validation.

This change only defines the fields, flags and validation. Changes 3–5 implement the behavior behind them.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `tenant-model`: ADDED "Suspend field", "Per-tenant image field", "Lifecycle flags".

## Impact

- Code: `controlplane/api/v1alpha1`, the generated CRD under `deploy/base`, the controlplane-local `gen` client, and the `cmd/operator` flags.
- **Backward compatible.** Both spec fields are optional, and existing Tenants keep their current behavior.
- **No headscale core change.**
- Depends on: `harden-operator-correctness`, since both edit `cmd/operator/main.go`.
- Enables: `release-tenant-resources`, `tenant-suspend-resume`, `per-tenant-headscale-version`.
- Scenario support: the LC-5 negative control (CEL rejects a tag-only image) rests on task 2.1.
