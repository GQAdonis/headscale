# Debt inventory — tenant-lifecycle-hardening

Generated 2026-11-14 from `multi-tenant-control-plane/review/final/*/findings.json` (WARNING findings only; every CRITICAL was fixed in `fcbe64f6`) plus the reflection's Technical Debt list. Disposition is OPEN for every row until plan assigns it.

## Final-review WARNINGs

| ID | Slice | Location | Claim | Proposed verification |
| --- | --- | --- | --- | --- |
| W-01 | api-exec | `controlplane/internal/podexec/exec.go:119` | The security-sensitive exec fallback and response-handling code has no regression tests, including the fallback test that the source comment claims already pins the behavior. | unit/envtest case reproducing the claim, then fix |
| W-02 | cmd | `controlplane/cmd/operator/main.go:556` | Manager cache filters only Namespace/NetworkPolicy/Deployment/HTTPRoute; Secrets/ConfigMaps read via the cached client would get cluster-wide informers. | unit/envtest case reproducing the claim, then fix |
| W-03 | cmd | `controlplane/cmd/operator/main.go:661` | /verify Runnable may sit in the leader-election group; readyz is Ping only. | unit/envtest case reproducing the claim, then fix |
| W-04 | cmd | `controlplane/cmd/operator/main.go:347` | --api-key-expiration accepts zero durations like 0d. | unit/envtest case reproducing the claim, then fix |
| W-05 | cmd | `controlplane/Makefile:42` | verify-generated ignores untracked generated files. | unit/envtest case reproducing the claim, then fix |
| W-06 | controller-a | `controlplane/internal/controller/adminkey.go` | A failed Secret write after a successful mint leaves a valid admin API key untracked and outside all subsequent expiry processing. | unit/envtest case reproducing the claim, then fix |
| W-07 | controller-a | `controlplane/internal/controller/adminkey.go` | Successful replacement produces a different AdminKeyReady message on the following reconcile, defeating the stated goal of avoiding a status rewrite. | unit/envtest case reproducing the claim, then fix |
| W-08 | controller-a | `controlplane/internal/controller/adminkey.go` | The substantial new reconciliation, rotation, namespace-adoption, and RBAC behavior has no accompanying tests despite explicit required test cases and the project's tests-for-new-features constraint. | unit/envtest case reproducing the claim, then fix |
| W-09 | controller-b | `controlplane/internal/controller/route.go:172` | The drift predicate treats API-server defaulting inside compared route fields as operator-owned drift, which can cause perpetual HTTPRoute updates and watch-triggered reconciles. | unit/envtest case reproducing the claim, then fix |
| W-10 | controller-b | `controlplane/internal/controller/tenant_controller.go:1` | The substantial new reconciliation, credential and routing behavior has no accompanying test changes, including regression coverage explicitly required by the remediation specification. | unit/envtest case reproducing the claim, then fix |
| W-11 | deploy-base | `deploy/base/README.md:53` | The database-upgrade runbook derives the role name from the raw Tenant name, so it fails for valid hyphenated tenants. | unit/envtest case reproducing the claim, then fix |
| W-12 | deploy-components | `deploy/components/monitoring/servicemonitor.yaml:34` | The final relabel rule drops every scrape target rather than only targets with an empty tenant label because Prometheus Operator omits an empty `regex` from its generated relabel configuration and Prometheus then defaults it to `(.*)`. | unit/envtest case reproducing the claim, then fix |
| W-13 | fixes | `controlplane/internal/pgprovision/provisioner.go:320` | The advisory-lock wait is not bounded by the provisioner itself: PostgreSQL defaults lock_timeout to 0, so with the default setting and a deadline-free context a stuck lock holder can block role creation indefinitely and ErrCapacityLockBusy is never returned. | unit/envtest case reproducing the claim, then fix |
| W-14 | fixes | `controlplane/internal/controller/route.go:124` | No regression tests accompany the new behavior, contrary to the tests-for-new-features constraint. | unit/envtest case reproducing the claim, then fix |
| W-15 | pgprovision | `controlplane/internal/pgprovision/provisioner.go` | Reconciliation does not remove explicit cross-tenant CONNECT grants on an existing database. | unit/envtest case reproducing the claim, then fix |
| W-16 | pgprovision | `controlplane/internal/pgprovision/provisioner.go` | The rollback path can block indefinitely after the reconcile context has been canceled. | unit/envtest case reproducing the claim, then fix |
| W-17 | verify | `controlplane/internal/verify/fanout.go` | TenantCalls undercounts tenant calls whenever a decision returns before every result is received. | unit/envtest case reproducing the claim, then fix |
| W-18 | verify | `controlplane/internal/verify/fanout.go` | The new verify package has no tests for its required concurrency, caching, ordering, and observability behavior. | unit/envtest case reproducing the claim, then fix |
| W-19 | workload-hsconfig | `controlplane/internal/hsconfig/derpcheck.go:61` | SC-7 DERP oracle treats a missing derp.urls key like an empty list (false negative); the renderer always emits urls: []. | unit/envtest case reproducing the claim, then fix |
| W-20 | workload-hsconfig | `controlplane/internal/hsconfig/safety.go:56` | CheckServerURL/Render accept empty or non-canonical base domains (case, trailing dot). | unit/envtest case reproducing the claim, then fix |
| W-21 | workload-hsconfig | `controlplane/internal/workload/networkpolicy.go:104` | Validate accepts empty PodLabels for gateway/operator peers and tenant-prefixed peer namespaces (flag misconfiguration widens the allow policy). | unit/envtest case reproducing the claim, then fix |

## Other logged debt (reflection, Technical Debt)

| ID | Item | Location | Required outcome | Verification |
| --- | --- | --- | --- | --- |
| D-01 | `REVOKE … FROM PUBLIC` XX000 "tuple concurrently updated" under concurrent provisioning | `controlplane/internal/pgprovision/provisioner.go` | Serialized (advisory lock) or idempotently retried with a bounded, logged retry | envtest/integration: N tenants provisioned concurrently, no XX000 surfaced as a failed condition |
| D-02 | Gateway API discovered once at operator start | `controlplane/cmd/operator/main.go` (setup) | Operator picks up Gateway API CRDs installed after start, or fails readiness explicitly | envtest: install CRDs after manager start, route stage converges |
| D-03 | CI workflow not wired | `controlplane/ci/controlplane.yml` → `.github/workflows/` | Build, vet, test, lint, kustomize render run on push for `controlplane/**`, `deploy/**` | Workflow run green on the branch (or `act` run if no push is authorized) |
| D-04 | No nix vendor hash for `controlplane/go.mod` | `flake.nix`, `flakehashes.json` | Operator decision: add a vendor hash and nix package, or document that the operator is built only by its Dockerfile | `nix build` of the operator succeeds, or the decision is recorded |
| D-05 | `refine-validate` QA ran on 0/7 changes | `.refiner/artifacts/` | Run per change of this phase at the final gate | `refinement_log.md` per change |
| D-06 | Two final-review slices same-family (`cmd`, `workload-hsconfig`) | `multi-tenant-control-plane/review/final/{cmd,workload-hsconfig}` | Cross-model re-review | `findings.json` with a non-Claude judge model |
| D-07 | Root `TestAPIv2/TSCLI` BLOCKED (`tscli` missing) | root module, environment | Install `tscli` (nix shell) or record as environment-only | Test PASS or a recorded waiver |
| D-08 | KBD phantom change row; `reconcile` exits 2 | canonical KBD state | Runtime-side repair (refused by `repair-identity`); out of product scope | `kbd-apply reconcile` exit 0 |
| D-09 | `models.toml` judge still `k3.1-pro` (524 timeouts); dispatch-judge resolver path assumes nested layout (needs `CLAUDE_PLUGIN_ROOT`) | `~/.prometheus/kbd/models.toml`, plugin pack | Operator-owned tooling config | Review dispatch without env overrides |
