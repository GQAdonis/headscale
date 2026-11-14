# Proposal: lifecycle-operator-docs

## Why

`docs/multi-tenancy/limitations.md` and `tenants.md#delete-a-tenant` still say that delete, suspend and upgrade are unsupported, and that a deleted Tenant is stuck with `DeletionNotSupported`. After this phase that is wrong. The operator-docs capability requires the docs to describe delivered behavior, using commands taken from the implementation and the e2e evidence (G-01, G-04).

## What Changes

- **7.1 (pre-boundary draft):**
  - `tenants.md`:
    - delete (grace period and purge; emergency finalizer removal and its consequences);
    - suspend and resume;
    - upgrade (roll forward, no rollback);
    - the new flags.
  - `limitations.md`: lifecycle table, accepted-risk wording (A4 relay sessions after delete or suspend, peer-to-peer paths during suspend), and the quarantine pool arithmetic.
  - `install.md`: the new flags; the controlplane CI workflow; the D-04 decision (operator built only by its Dockerfile).
  - Verification-status statements are left as `PENDING-BOUNDARY` markers.
- **7.2 (post-boundary):** replace every `PENDING-BOUNDARY` marker with the boundary run's evidence (run ID, scenario verdicts), then do a verification reading of every page against the code.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `operator-docs`: MODIFIED "Install prerequisites", "Limitations stated", "Tenant, DERP and metrics usage" and "Commands match delivered behavior". The docs now cover delete, suspend, upgrade, the flags, quarantine arithmetic, CI and the vendor-hash decision, and verification statements cite the boundary evidence.

## Impact

- Docs only: `docs/multi-tenancy/**`, formatted with `mdformat` per the repository's docs hooks.
- No code changes, and **no headscale core change**. A docs-only edit does not invalidate product evidence.
- Depends on: `lifecycle-acceptance`. 7.1 runs after its review closes, and 7.2 after the boundary run.
- Owner: docs-writer (7.1, 7.2).
- No design.md: there are no technical decisions beyond content.
