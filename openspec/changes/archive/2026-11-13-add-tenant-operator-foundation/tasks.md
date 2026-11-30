# Tasks: add-tenant-operator-foundation

Model assignments: see `.kbd-orchestrator/phases/multi-tenant-control-plane/plan.md` → Task model assignments, rows `multi-tenant-control-plane | add-tenant-operator-foundation | <task id>`.

## 1. Tenant CRD, operator skeleton, prefix allocator and module guardrails

- [x] 1.1 Scaffold controlplane/ module: go.mod with replace => ../, manager main, controller-gen as a go tool, Makefile generate/manifests targets
- [x] 1.2 Define Tenant v1alpha1 types and CRD: name DNS label <=40 chars, reserved names derp/api/ts/www/auth/admin/controlplane rejected by CEL; admission tests at 40 (accepted) and 41 (rejected) characters; status conditions, hostname, magicDNSBaseDomain, ipv4Prefix, ipv6Prefix
- [x] 1.3 Implement prefix allocator over a ConfigMap ledger with resourceVersion conflicts, plus unit tests for concurrent allocation, reuse after restart and pool exhaustion
- [x] 1.4 Implement Tenant reconciler skeleton: namespace tenant-<name> with tenant labels, prefix allocation into status, deletion finalizer reporting DeletionNotSupported, envtest suite
- [x] 1.5 Write deploy/base: CRD, ServiceAccount, least-privilege ClusterRole (incl. pods/exec), operator Deployment, default-deny NetworkPolicy template, kustomization
- [x] 1.6 Add controlplane CI workflow (build, vet, test, race, lint, kustomize build), kept out of upstream PRs, and wire the module-scoped constraints
