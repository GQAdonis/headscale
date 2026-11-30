# Proposal: add-tenant-operator-foundation

## Why

Headscale serves exactly one tailnet per process (`hscontrol/api/v2/users.go`, `singleTailnetID = "1"`), so multi-tenancy has to come from an external control plane that runs one headscale instance per tenant. Nothing exists yet: no `controlplane/` module, no Tenant API, no deploy manifests. Every later change (database, instance, routing, DERP, acceptance) builds on the tenant model, namespace and address allocation defined here.

## What Changes

- New nested Go module `controlplane/` with `replace github.com/juanfont/headscale => ../` (decision 2a) and a controller-runtime manager. It may import only `gen/client/v1` from the core module.
- New cluster-scoped `Tenant` v1alpha1 CRD. Names are lowercase DNS labels of at most 40 characters; reserved names `derp`, `api`, `ts`, `www`, `auth`, `admin`, `controlplane` are rejected at admission by CEL.
- Derived identifiers: namespace `tenant-<name>`, Postgres identifier `hs_<name>` (hyphens mapped to underscores), hostname `<name>.know-me.tools`, MagicDNS base domain `<name>.ts.know-me.tools`.
- Reconciler skeleton that creates and labels the tenant namespace and records derived values in status.
- Prefix allocator: each tenant gets a disjoint IPv4 `/22` from `100.64.0.0/10` and IPv6 `/64` from `fd7a:115c:a1e0::/48` (decision 8a), recorded in a ConfigMap ledger written with optimistic concurrency.
- Deletion is unsupported this phase: a finalizer holds the Tenant and reports `DeletionNotSupported`.
- `deploy/base`: CRD, ServiceAccount, least-privilege ClusterRole (including cluster-wide `pods/exec`, required by decision 1a), operator Deployment, default-deny NetworkPolicy template, kustomization.
- Module-scoped CI job (build, vet, test, race, lint, `kustomize build`) kept out of upstream PRs, plus the module-scoped constraints in `.kbd-orchestrator/constraints.md`.

## Capabilities

### New Capabilities

- `tenant-model`: the Tenant resource, its naming and derived-identifier rules, per-tenant address allocation, tenant namespace creation, the deletion guard, and the operator's packaging and module boundary.

### Modified Capabilities

None.

## Impact

- New: `controlplane/` (own `go.mod`), `deploy/base/`, a CI workflow for the nested module.
- Headscale core: no changes. Root `./...` does not descend into `controlplane/`, so module-scoped checks are required.
- Cluster: a new CRD and an operator ServiceAccount with cluster-wide `pods/exec` (risk recorded in design.md).
- Depends on: none. Enables: provision-tenant-database, provision-tenant-headscale-instance and all later changes.
- Scenario ownership: SC-8 (task 1.3); the SC-1 negative control (reserved name) relies on task 1.2.
