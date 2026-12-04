# Tasks: harden-operator-correctness

Model assignments: see `.kbd-orchestrator/phases/tenant-lifecycle-hardening/plan.md` → Task model assignments, rows `tenant-lifecycle-hardening | harden-operator-correctness | <task id>`. Every task is owned by controlplane-engineer. Acceptance criteria are in design.md → Task ownership and acceptance.

## 1. Harden operator correctness

- [x] 1.1 cmd/controller: W-02, W-03, W-04, W-06, W-07, W-09, and D-02 (Gateway API CRDs installed after operator start are discovered and the route stage converges, without a restart). Owner: controlplane-engineer
- [x] 1.2 pgprovision: W-13 (`SET lock_timeout` bounded by the reconcile deadline), W-15 (revoke explicit cross-tenant CONNECT grants), W-16 (rollback on a context detached with its own bound), D-01 (`REVOKE … FROM PUBLIC` serialized under the advisory lock, plus a bounded retry on XX000). Owner: controlplane-engineer
- [x] 1.3 verify/hsconfig/workload/deploy: W-12 (ServiceMonitor relabel drops only targets with an empty tenant label), W-17, W-19, W-20, W-21. Owner: controlplane-engineer
- [x] 1.4 Regression tests for the test-debt WARNINGs: W-01 (podexec fallback and response handling), W-08 (adminkey rotation and adoption), W-10/W-14 (controller credential and route paths), W-18 (verify concurrency, caching, ordering and metrics). Owner: controlplane-engineer
- [x] 1.5 Tooling. Owner: controlplane-engineer
  - CI: `.github/workflows/controlplane.yml` (D-03) runs build, vet, test, `golangci-lint` and the `kustomize build` loop.
  - Makefile: W-05 (`verify-generated` also fails on untracked output).
  - README: W-11 (the README runbook maps hyphens to underscores).
  - D-04 decision note in `controlplane/README` or `deploy/base/README.md`.
