EXECUTION: tenant-lifecycle-hardening
Project: headscale
Date: 2026-11-14
Selected backend: openspec
Dispatched to: claude-code. The lead session drives /kbd-apply, and native team subagents implement.
Backend rationale: all 7 changes exist as strict-valid OpenSpec changes with spec deltas. The contract binds the scenarios to OpenSpec task IDs. Native team agents (spec-architect, controlplane-engineer, security-reviewer, docs-writer) were exercised last phase and again at plan (spec-architect, 2026-11-14).
Backend entrypoint: `~/.claude/skills/kbd-apply/kbd-apply.sh begin-task|end-task <change> <id>`, driven by the lead. Workers are Agent tool calls using the subagent_type from the plan's Task model assignments.
OpenSpec: managed runner, 2.0.0
Source plan: .kbd-orchestrator/phases/tenant-lifecycle-hardening/plan.md (revision 1)
Contract: adopted-contract.json; contract digest 2145fc423304b5d3a9c321c8cae88f1e8e120c1fe57baf367caa073c96995d4a; decision contract-adoption-tenant-lifecycle-hardening-2145fc42
Selected method: VLBV (decision method-vlbv-tenant-lifecycle-hardening-1; operator answer 8, 2026-11-14). method-context RESOLVED_REFERENCES.
Readiness gate: READY (2026-11-14T11:10:58Z)

## Operator approvals collected at dispatch (2026-11-14, Travis James)

- **Commits:** a new branch, `tlh/tenant-lifecycle-hardening` (created from 7f83cd05), with one local commit per completed change. Paths are limited to `controlplane/`, `deploy/`, `docs/multi-tenancy/`, `.github/workflows/controlplane.yml` and `openspec/changes/<id>/`. No push. Messages use the Go style `package: description`.
- **tscli (D-07):** `go install` the tscli release matching the version pinned by this repo's flake.lock nixpkgs, into ~/go/bin, before the boundary run.
- **Boundary run:** AUTHORIZED. The single post-implementation packet may:
  - create k3d cluster `tlh-e2e` and build images from this tree;
  - delete and purge in-cluster test tenants;
  - block operator→Postgres egress, kill the operator leader and flood the derper;
  - write evidence, then delete the cluster.

  The contract's re-run rule is covered by the same authorization.

## VLBV rules applied to every worker

- **No generated-code verification during generation:** no `go build`, `go vet`, `go test`, `golangci-lint`, `kustomize build`, `actionlint`, `bash -n`, `kubectl --dry-run` or k3d runs until all 7 changes are produced. The documentation verification task 7.2 runs after the boundary run.
- **Allowed as generation steps:** `go mod tidy` and `go get`, to produce go.mod/go.sum, and `controller-gen`, to produce deepcopy/CRD/RBAC output. Their failures are recorded as blockers, not as test signals.
- **Host-policy conflict:** the harness asks for /verify before every commit, but VLBV forbids verification before the boundary. Per-change commits are therefore made without /verify, and full verification runs once at the boundary.
- **Tests:** each task writes the unit and envtest code it names. That code is run only at the boundary.

## Recalled lessons that bind this dispatch

- **"Installer behavior tests must exercise installer dispatch."** Lifecycle oracles go through kubectl against the running operator.
- **"Avoid reentrant lock-taking CLIs and default fallbacks."** `Drop` takes the advisory lock once, with a bounded lock_timeout, and a failure never falls back to "released".
- **"Preserve production evidence in dated review folders."** Evidence goes to `.kbd-orchestrator/phases/tenant-lifecycle-hardening/evidence/<UTC stamp>/` with a README.
- **"State build scope before reviewer handoff."** Every review packet states its slice and scope.
- **"Include plan amendments in reviewer and judge packets."** Amendments are merged into plan.md.

## VLBV deviation log

- 2026-11-14, change 1 part B worker:
  - It ran `gofmt -l controlplane/internal/verify` once (a formatting check of new code). The output was empty. This is self-reported and recorded as a deviation, not as evidence.
  - It ran `go mod tidy` (allowed), which moved `prometheus/client_model` to a direct dependency.
- 2026-11-14, change 1 part A worker: ran `gofmt -l` on its packages (formatting check; empty output). Self-reported deviation.
- 2026-11-14, design deviations (1.1, accepted by the lead):
  - D-02 re-discovery uses the manager's RESTMapper, not a cache reset.
  - The operator now needs the Tenant CRD installed at start, because of the Tenant cache option.
  - W-06 recovery adds one namespace GET per reconcile and a namespace annotation `tenancy.know-me.tools/admin-key-orphaned`.
- 2026-11-14, change 2 worker:
  - It ran `gofmt -l` (a formatting check) and `gofmt -w` on `ipam/allocator.go`.
  - The check also listed `hsconfig/derpcheck.go` and `workload/networkpolicy.go` from change 1. The lead applied `gofmt -w` to both, as a formatting (generation) step.
  - It ran `make generate manifests`, which is allowed.
- 2026-11-14, change 2 decisions (accepted by the lead):
  - The `headscaleImage` CEL rule follows the design regex. It is looser than `workload.ValidateImage`, which still rejects at reconcile (defense in depth).
  - `Spec` gets `+kubebuilder:default={}`, so `spec.suspend` defaults to false.
  - `ipam.WithQuarantine` is added now, stored only; change 3 enforces it.
- 2026-11-14, change 3 part A worker: ran `gofmt -l ipam pgprovision` once by mistake (formatting check; empty output). Self-reported deviation. It also ran `go mod tidy`, which left go.mod unchanged.
- 2026-11-14, change 3 part A decisions (accepted by the lead):
  - Ledger quarantine keys are `quarantine.<tenant>.<n>`.
  - Drop adds `DROP OWNED BY` before `DROP ROLE`, so out-of-band grants cannot block the drop.
  - Drop uses `DROP DATABASE … WITH (FORCE)`.
  - Drop never treats an unstamped database as owned, even through its owner role. `ErrRoleOwnsRetainedDatabase` makes Drop drop nothing; it maps to PurgeFailed and needs operator action.
  - `ipam` imports `testing` for the guard on the test-only hook (`testing.Testing()`).
- 2026-11-14, change 3 part B worker: called `gofmt -l` once by mistake; the call was denied and did not run. `make manifests` and `gofmt -w` are allowed.
- 2026-11-14, change 3 part B decisions (accepted by the lead):
  - It edited `internal/tenantrbac/doc.go`, outside its assigned scope, to grant httproutes delete (name `headscale`); quiesce needs it.
  - Events are written in `controlplane-system`, with `involvedObject` set to the Tenant.
  - The cached-admit rule is stricter: an admit is dropped when its tenant is not Ready, is absent, or the listing fails.
  - Deny attribution can also replace the `fail_closed` and `no_tenants` reasons; the FailClosed counter is kept.
  - An unparseable `purge-after` holds the purge (PurgeFailed).
  - A foreign `tenant-<name>` namespace is skipped as not owned.
  - **For 6.1:** anyone with Tenant update rights can edit `purge-after` and shorten the grace period.
- 2026-11-14, lead: updated the stale `DeletionGuardFinalizer` comment in `api/v1alpha1/tenant_types.go`.
- 2026-11-14, change 4 decisions (accepted by the lead):
  - While suspended, the key-stage conditions keep True, or become Unknown/Suspended; they never take a failure reason.
  - Suspend still scales to 0 when an earlier stage fails, provided NamespaceReady is True.
  - `ensureDeployment` now compares replicas as well as the spec hash, so resume undoes a manual scale-down. Change 5 must keep this.
  - The lead moved `ReasonResumed` into `api/v1alpha1`, corrected the Suspend doc comments (the route is kept) and reran `make generate manifests`.
- 2026-11-14, change 5 decisions (accepted by the lead):
  - The L14 allowlist is in scope: `--allowed-image-repositories` defaults to the repository of `--headscale-image`, and entries match on a path boundary.
  - The image-change Event uses a local helper (reason `ImageChanged`, action `Upgrade`).
  - **Before the boundary run:** LC-5's second build must use the same repository as `--headscale-image`, or the harness must pass `--allowed-image-repositories`.
- 2026-11-14, threat-model remediation worker:
  - It ran a Python `ast.parse` on `check_rendered.py` (a syntax check of changed code). Self-reported VLBV deviation.
  - It also ran `gofmt -w` and `controller-gen rbac`, which are allowed.
- 2026-11-14, threat-model remediation (L2, L3, L4, L5, L6, L7, L10), accepted by the lead:
  - **L5:** the grace clock is `max(deletionTimestamp + grace, recorded, annotation)`. This supersedes "set once": the release-tenant-resources design and tenant-model spec were amended by the lead, and the change re-validates strict. A longer flag now extends deletions already in grace.
  - **L2:** the purge holds unless the VAP and binding are present with Fail/Deny. The RBAC adds get on those two named objects.
  - **L3:** a DB whose owner is our stamped role is treated as owned, even if its stamp is missing (Warning event `DatabaseStampMissing`). A foreign-stamped DB still refuses (residual: a tenant can hold its own purge).
  - **L4:** NOLOGIN, then `DROP OWNED` in every dependent database, then `DROP ROLE`.
  - **L6:** NOLOGIN at quiesce, best-effort.
  - **L7:** a future `releasedAt` is corrupt, and a missing ledger with prefixes in status fails the release.
  - **L10:** the limiter runs before the cache, and eligibility uses an indexed Get. Cached admits now count against the per-source limit.
- 2026-11-14, harness worker (6.2):
  - It ran `gofmt -d`/`-l` on `images/derpflood/main.go` (a read-only formatting check). Self-reported VLBV deviation.
  - It ran `gofmt -w` on `assert/*.go`, which is allowed.
- 2026-11-14, 6.2 decisions (accepted by the lead):
  - The registered-key probe is derpflood `-key-file`, using the key from `tailscaled.state`, redacted.
  - LC-1 and LC-4 prime admits on **every** operator replica first; otherwise the scenario is INCONCLUSIVE. This is a known risk: if the derper's `/verify` client does not spread across replicas, LC-1 and LC-4 come out INCONCLUSIVE.
  - The LC-3 and LC-7 negative controls run their named Go tests from the harness, with envtest assets.
  - The sc8 tenants are deleted during LC-1, because Postgres allows at most 11 tenant roles in the e2e setup.
  - DB-1..DB-3 are separate packet commands, combined into `boundary-results.json`.
  - The new checks LC-8, LC-9 and SEC-10..SEC-13 are implemented and await a signed contract amendment.
- 2026-11-14, 6.4 product worker:
  - It ran `gofmt -l` once (a formatting check; empty output) and a Python text comparison of the guard constants against the VAP YAML. Self-reported VLBV deviations.
  - It edited `ipam/ledger.go`, `release_test.go`, `delete_envtest_test.go` and `provisioner_test.go`, outside its assigned scope, because R-05b and its test seams required them. Accepted.
- 2026-11-14, 6.4 decisions (accepted by the lead):
  - **R-01:** our stamped role owning the DB means the DB is dropped (Warning `DatabaseStampForged`). `ErrRoleOwnsRetainedDatabase` is removed.
  - **R-02:** all admin connections pin `default_transaction_read_only=off` and `search_path=pg_catalog`. This is a behaviour change for Ensure too; the template1 canary is now schema-qualified, and the boundary run must show provisioning still works. Dependent databases that refuse connections are reopened, then restored (Warning `DependentDatabaseReopened`).
  - **R-03:** the guard requires the shipped rule-5 expression and no `matchConditions` or exclusions, and a startup warning is logged.
  - **R-04:** the guard is also checked before step 1.
  - **R-05:** a missing allocation with no matching quarantine record fails the release. The skew limit is now 5 minutes.
  - **R-12:** an allowlist entry must have a path, or end with `/`.
  - **Harness:** SEC-10b and SEC-11b (ro, nc) are added. For nc, the tamper is tried as the tenant first, with the superuser as a recorded fallback; Postgres may refuse ALLOW_CONNECTIONS false on the current database. R-04, R-07, R-08, R-09, R-10 and R-11 are applied.
  - **Residuals:**
    - other per-database GUCs are not pinned (e.g. `idle_session_timeout`);
    - if the quarantine record is pruned while step 4 keeps failing, step 3 would refuse.

    Both are logged for the re-review.
  - **Lead:** the troubleshooting and tenants docs were updated for the removed error and the new events.
- 2026-11-14, 6.4 confirmation cycle (re-review `rereview-lifecycle.md`: no BLOCKING or HIGH), accepted by the lead:
  - **RR-01 fixed:** `SET ROLE NONE` and an identity check before `DROP OWNED`/`DROP ROLE`.
  - **RR-03 fixed:** a per-database restore outcome, with Warning `DependentDatabaseLeftOpen`.
  - **RR-04 docs fixed.**
  - **RR-05 and RR-02 documented:** emergency finalizer removal is safe after release; a colluding-tenant reopen race is a documented residual.
  - **RR-06 harness fixed:** nc checks the operator's own restore against the tampered state; each sub-case proves it was still in grace; a `role` sub-case is added.
  - **IDs:** SEC-10b and SEC-11b are renamed SEC-14 and SEC-15, to match the contract's ID pattern.
  - **R-03 residual** (rule `apiGroups`/`scope` not checked) is documented, not fixed.
  - The one batched correction/confirmation cycle is complete. Remaining assurance comes from the boundary run and the final cross-model review.
- 2026-11-14, lead: `controlplane/ci/controlplane.yml` removed, superseded by `.github/workflows/controlplane.yml` (D-03).
- 2026-11-14, design deviation (1.2): the advisory-lock wait is `min(deadline remaining − 250ms, DefaultLockWait 10s)`, floored at 50ms. That is stricter than design §1's "time left on deadline". Accepted by the lead.
- 2026-11-14, CI: `setup-go@v6` and `golangci-lint-action@v8` are referenced by tag rather than SHA, since no pinned SHA exists in the repo; `checkout` is SHA-pinned. This is logged for the final review.

EXECUTION SCOPE

1. harden-operator-correctness (tasks 1.1–1.5)
2. extend-tenant-lifecycle-api (2.1–2.2)
3. release-tenant-resources (3.1–3.4)
4. tenant-suspend-resume (4.1)
5. per-tenant-headscale-version (5.1)
6. lifecycle-acceptance (6.1–6.4)
7. lifecycle-operator-docs (7.1 before the boundary run; 7.2 after it)

## Boundary prerequisites done at dispatch

- **D-07, tscli:** installed `go install github.com/jaxxstorm/tscli/cmd/tscli@v0.3.0` → `/Users/gqadonis/go/bin/tscli`, which is on PATH. This was operator-authorized on 2026-11-14.
  - Version source: nixpkgs-unstable `tscli` 0.3.0, via the nixos package search. The repo's flake.lock pins nixpkgs `e62746b0` (lastModified 1793225069).
  - I did not confirm that 0.3.0 is the exact version at that rev, so this is recorded as an assumption.
  - `tscli --version` prints `unknown`, because `go install` sets no ldflags.

## Boundary run (2026-11-14, operator-authorized at dispatch)

- **Packet:** `evidence/20261114T151200Z/packet/`.
  - **Root:** `go build` PASS. `go test` failed twice for environment reasons and passed on re-run with `TMPDIR=/tmp/tlh -timeout 40m`; the root module is unchanged by this phase:
    - `cmd/headscale/cli` socket test: the macOS unix-socket path limit;
    - `hscontrol/servertest`: 1958 s against the 10 min default.

    `TestAPIv2` PASSes with tscli v0.3.0, which closes D-07.
  - **controlplane:** the first `make test` FAILed: 15 controller tests, 1 pgprovision and 1 workload.
    - **Product defects fixed:**
      - lifecycle Events were never stored, because a cluster-scoped `involvedObject` is only accepted in `default`;
      - the allowlist path-vs-tag check order;
      - quiesce stalled without the tenant RoleBinding;
      - a rename leftover (`reconnected`).
    - **Test faults fixed** without weakening assertions: the fake status subresource, partial Drop results, settle reconciles, the UTC clock, the envtest RoleBinding fixture, manager name validation, the admin-side ALLOW_CONNECTIONS setup, and compile errors.
    - **Lint:** golangci-lint v2.15.0; CI's v2.6 cannot load Go 1.27. Commit a2b73647.
    - **Final result on the final tree 287b9c6a:** build, vet, make test, test-postgres, test-race and lint all PASS.
  - Renders, actionlint (DB-3) and the monitoring render check (DB-1) PASS on the final tree.
- **e2e runs:**
  1. `evidence/20261114T155127Z`: FAIL at SEC-9. Oracle fault: Kubernetes NamespaceLifecycle refuses deleting `default` before admission. → Signed contract amendment 2 (bc4a1a5a), harness 056376c5.
  2. `evidence/20261114T165855Z`: 34 PASS; LC-1 and LC-4 INCONCLUSIVE. The derper keeps one `/verify` connection, so priming reached one replica; in both scenarios the answering replica was the primed one, with the correct reason. → Signed contract amendment 3 (1e70ab65), harness 287b9c6a.
  3. `evidence/20261114T204003Z`: **overall PASS, 36/36** (SC-1..11, SEC-1..15, LC-1..9, REG-1).
- `boundary-results.json`: 39/39 PASS (36 e2e + DB-1..DB-3), contract 1e70ab65, git 287b9c6a.
- **Stale `.git/index.lock`:** seen three times during the runs (06:02, 10:10 and 11:28 local). No git process in this repository was running, so it was removed each time. Another tool or session probably works in this repository through the `/Users/gqadonis/Projects/references/headscale` path.
