# Proposal: multi-tenancy-operator-docs

## Why

Operators need accurate instructions to install and run the multi-tenant control plane, and to know what it does not do yet (G-08). Documentation written before the e2e run would drift, so it is written from the harness transcript after the isolation acceptance closes.

## What Changes

- New `docs/multi-tenancy/` pages: `index` (architecture overview), `install` (prerequisites: DNS-01 provider, wildcard DNS for `*.know-me.tools`, a separate `derp.know-me.tools` record to the derper LoadBalancer, LoadBalancer support, Gateway API, Envoy Gateway, cert-manager, Postgres admin Secret), `tenants`, `derp`, `metrics`, `limitations`, `troubleshooting`.
- Limitations page states the deferred lifecycle: no upgrade, backup/restore, suspend or delete; the finalizer and `DeletionNotSupported` behavior; NOT_EXERCISED production DNS-01.
- Every command is taken from the e2e harness transcript and cross-checked against the implementation and evidence.

## Capabilities

### New Capabilities

- `operator-docs`: operator-facing documentation of the multi-tenant control plane that matches delivered behavior.

### Modified Capabilities

None.

## Impact

- New: `docs/multi-tenancy/*.md` (formatted with `mdformat` per the repo's docs hooks). No code changes.
- Depends on: tenant-isolation-acceptance (docs start only after zero open blocking security findings).
- Owner: docs-writer (tasks 7.1, 7.2). No design.md: no technical decisions beyond content.
