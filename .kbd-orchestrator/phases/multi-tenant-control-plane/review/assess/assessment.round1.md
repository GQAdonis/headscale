ASSESSMENT: multi-tenant-control-plane
Project: headscale
Date: 2026-11-09
Codebase baseline: Upstream headscale at 48416ce0 (single tailnet per instance); no control-plane, deploy or multi-tenancy code exists yet — this phase is greenfield on top of an unmodified core.
Cross-tool progress: none

## Prior context cited

- Lesson (project, kbd-new-phase delta): "The goals are in … goals.md. I wrote them from the architecture we agreed on, since none were given with the command." → The goals were authored by the agent, not the operator. This assessment therefore treats goal wording as provisional and tests it against the code; two goals (G-02, G-04) are found to need revision (see Spec Gap Summary).
- Lesson (project, agent-team-creator delta): "I haven't launched any of these agents, so nothing yet confirms a harness actually finds or runs them." → Team discovery/invocation is unverified evidence; planning must not assume parallel native delegation works in every harness.
- Lesson (user): "Default verification demos to agent-run with a recorded operator authorization; reserve operator-hands requirements for account-bound actions and judgment calls." → Shapes acceptance: the create-tenant → node-joins demo should be agent-run (kind/k3d cluster + tailscale client container), with operator authorization recorded in the change's design.md/execution.md.
- The shell-startup lesson does not apply to this phase.

## Knowledge gaps

None recorded in prior-context.md.

IMPLEMENTATION STATUS
- Control-plane module (`controlplane/`, own go.mod): MISSING — directory does not exist.
- Tenant CRD + reconciler (operator): MISSING.
- Per-tenant provisioning (config render, Postgres DB/user, admin API key): MISSING.
- Hostname routing incl. `/ts2021` upgrade: MISSING in this repo. Core side is ready: `hscontrol/app.go:526-527` serves GET/POST `/ts2021` (`hscontrol/noise.go:62`) on the main listener, so any HTTP/1.1-upgrade-capable ingress routing by Host can front an instance.
- Tenant lifecycle (upgrade/backup/suspend/delete): MISSING. No built-in backup command exists in `cmd/headscale/cli/`; with Postgres, backup = pg_dump/PITR outside headscale.
- Deploy artifacts (`deploy/`, Kustomize): MISSING. Repo has no k8s manifests; headscale images are published via goreleaser on `gcr.io/distroless/base-debian13` (`.goreleaser.yml:106`, plus a `:debug` variant) and a nix `buildLayeredImage` (`flake.nix:161`).
- Docs (`docs/multi-tenancy/`): MISSING.
- OpenSpec specs/changes: MISSING — `openspec/specs/` and `openspec/changes/` contain only `.gitkeep`.
- Headscale admin API usable by the control plane: DONE (upstream). HTTP `/api/v1` (Huma/OpenAPI, Bearer API key, `docs/ref/api.md`) with a generated Go client `gen/client/v1` (oapi-codegen; only external import `github.com/oapi-codegen/runtime`) covering users, nodes, pre-auth keys, API keys, policy (get/set/check), health. Tailscale-compatible `/api/v2` exists but is pinned to the single tailnet `-` (`hscontrol/api/v2/README.md`).
- Per-instance Postgres support: DONE (upstream) — `Database DatabaseConfig` (`hscontrol/types/config.go:139`).
- Per-instance metrics: DONE (upstream) — `metrics_listen_addr` (`config-example.yaml:24`).

CROSS-TOOL PROGRESS
- NONE — no changes recorded in progress.json (implementation 0/0).

SPEC GAP SUMMARY
- **gRPC no longer exists (stale assumptions).** Commit `560b6d81` (2026-06-19, "hscontrol: remove the proto, gRPC and grpc-gateway stack") deleted `proto/` and the gRPC server. Goal G-02 ("gRPC/v2 API"), the `controlplane-engineer` prompt, the `core-engineer` ownership of `proto/**`/`gen/**` as proto output, and AGENTS.md ("Protobuf regeneration", `grpcv1.go`, `make generate` → buf) are all stale. The control plane must use `gen/client/v1` over HTTP. `make generate` now runs `go generate ./...` + `make client` (OpenAPI → oapi-codegen).
- **API-key bootstrap gap (blocking for automation).** A new instance has no API key; the only documented way to mint the first one is `headscale apikeys create` on the host via the unix socket (`docs/ref/api.md`; `unix_socket` default `/var/run/headscale/headscale.sock`, `config.go:610`). No config/env seed was found (`cli.api_key` at `config.go:1535` is client-side only). Options for plan: (a) operator runs `headscale apikeys create` via pod exec/init container (the distroless image contains the binary); (b) a small upstream-compatible core change to seed an API key from a file/secret at startup. Decide in plan; (b) is a core-engineer task with upstream-acceptance risk (UNKNOWN).
- **G-04 exceeds the adopted MVP.** The operator adopted "create tenant → node joins" as the shipped operation; upgrade, backup, suspend and delete are deferred. goals.md G-04 should be narrowed or moved to a later phase.
- **Importing `gen/client/v1` from a separate module** requires `require github.com/juanfont/headscale` plus a `replace => ../` for in-repo development. Only `gen/client/v1` should be imported; it pulls in a single third-party dependency at build time, but the headscale module's requirements still enter MVS. The `go.work` vs `replace` choice is open.
- **Per-tenant config surface conflicts.** `server_url` must not overlap `dns.base_domain` (`config.go:48-49`); per-tenant `server_url = https://<t>.<domain>` and MagicDNS base domain need a naming rule (e.g. `<t>.ts.<domain>`). Shared DERP needs TLS on the same `server_url` only when the embedded DERP is used (`config-example.yaml:78`); using external shared derpers avoids that.
- **Unplanned scope already present:** `.agent-team/`, routing blocks in AGENTS.md/CLAUDE.md, and the skill directories — tooling, not product; keep them out of upstream PRs.

BUILD HEALTH
- build check: FAIL (environmental) — `go build ./...` → `go: go.mod requires go >= 1.27.3 (running go 1.27.1; GOTOOLCHAIN=local)`. `GOTOOLCHAIN=local` is set in the user's Go environment (`go env GOTOOLCHAIN`), so no automatic toolchain download happens. This corrects the kbd-init summary, which assumed auto-download. Remedy: install Go ≥ 1.27.3, use `nix develop`, or run with `GOTOOLCHAIN=auto`.
- known violations: NONE observed (code untouched).
- test coverage: NONE for this phase's surface (nothing exists). Core baseline tests not run (build blocked).
- tooling: `golangci-lint`, `gofumpt`, `nix`, `mdformat`, `prettier` not on PATH → `make` targets and the lint constraint cannot run.

CONSTRAINT CHECK
- AGENTS.md violations: NONE in code. AGENTS.md itself is stale on proto/gRPC (documentation drift, upstream-owned; do not rewrite it in this phase).
- constraints.md violations: NONE. Two constraints are dead: `no-edits-to-gen` (proto-based logic; `gen/` is now OpenAPI-client output from `make client`) and `proto-separate-commit`. Both should be reworded to cover "regenerate clients via `make client`; do not hand-edit `gen/`".

GOAL PROGRESS
- G-01 OpenSpec defines model/provisioning/routing/lifecycle/API/acceptance: NOT MET — no specs or changes.
- G-02 controlplane/ module provisions per-tenant instances via "gRPC/v2 API": NOT MET; goal wording INVALID (gRPC removed) → revise to "headscale `/api/v1` via `gen/client/v1`".
- G-03 hostname routing incl. `/ts2021`: NOT MET (core endpoint ready; no ingress/routing exists).
- G-04 full lifecycle: NOT MET; OUT OF ADOPTED SCOPE beyond create (deferred by operator).
- G-05 deploy/ Kustomize + operator/CRD, shared DERP, no embedded credentials: NOT MET.
- G-06 core changes minimal and constraint-compliant: MET vacuously (no core changes); at risk if API-key seeding (option b) is chosen.
- G-07 tenant-isolation threat model + security review: NOT MET.
- G-08 docs match delivered behaviour: NOT MET.

## Adopted-outcome contract inputs

Operator answers recorded 2026-11-09 in this session (explicit operator instructions → adoption):

| Input | Value |
|---|---|
| User operation (shipped) | Operator creates tenant X; the instance comes up at `x.<domain>`, a pre-auth key is returned, a real Tailscale client joins X's tailnet, and it cannot see tenant Y's nodes. |
| Observed baseline | headscale serves exactly one tailnet per process (`hscontrol/api/v2/users.go:18`, `singleTailnetID = "1"`); admin API is HTTP `/api/v1`; no multi-tenant code. UNKNOWN: current core test pass rate (build blocked by toolchain); behaviour of the official image under k8s with Postgres (not exercised); upstream appetite for an API-key-seed hook. |
| Desired observable result | Two tenants created via the control plane on one cluster; each has its own headscale pod, Postgres database/user, hostname and pre-auth key; client in X joins and pings X peers; X's netmap contains no Y nodes. |
| Supported environments | Kubernetes with a Tenant CRD and controller (operator) in `controlplane/`; Kustomize in `deploy/`; official headscale image; shared Postgres server with one database and user per tenant; shared external DERP. Dev/verification on kind or k3d. |
| Required safety/security checks | Tenant isolation (no shared DB credentials, per-tenant Secrets, NetworkPolicy between tenant pods); no credentials in manifests (Secret references only); control-plane API restricted to operators (bearer token or OIDC); `.kbd-orchestrator/constraints.md` blocking rules; security-reviewer threat model with no open blocking findings. |
| Exclusions / deferred | Upgrade, backup/restore, suspend, delete-with-retention (later phase); tenant self-service API; non-k8s runtimes; SQLite tenants; billing/quotas; per-tenant OIDC beyond passing config through; upstreaming. |
| Risk acceptance | Operator-only API accepted (no tenant-scoped authz this phase). Shared Postgres server is a shared failure domain (accepted). The API-key bootstrap method is decided in plan; if it requires a core change, that change may not be accepted upstream. |
| Decision owner | Travis James (operator). |

## Value scenario discovery (bounded frontier)

| # | Actor → outcome | Source | Reason now | Likelihood | Constraints | Status |
|---|---|---|---|---|---|---|
| V1 | Operator creates tenant → node joins its own tailnet | Operator answer (MVP op) | Defines "shipped" | High | Isolation; no inline creds | **Adopted** |
| V2 | Node in tenant X cannot see/reach tenant Y | Operator answer (isolation clause) | Core promise of multi-tenancy | High | Netmap + network check | **Adopted** (part of V1) |
| V3 | Tenant instance survives pod restart with state intact (Postgres-backed) | Assumption: StatefulSet/Deployment restarts happen | Persistence regression would lose nodes | Medium | Postgres DB per tenant | Proposal |
| V4 | Two tenants created concurrently both converge | Assumption: reconciler concurrency | Operators batch-create | Medium | Idempotent reconcile | Proposal |
| V5 | Reconcile recovers drift (manually deleted Service/Ingress recreated) | kubernetes-operator practice | Operator pattern value | Medium | Owner refs | Proposal |
| V6 (rare-critical) | Control-plane bug leaks tenant X API key/DB creds to tenant Y's pod | Threat model | Catastrophic cross-tenant breach | Low/UNKNOWN | Per-tenant Secrets, RBAC | Proposal → security acceptance check |
| V7 | Upgrade/backup/suspend/delete | goals.md G-04 | — | — | — | **Deferred** by operator |

Calibration inputs unresolved: target tenant count per cluster (UNKNOWN), domain/wildcard TLS provider (UNKNOWN), Postgres provisioning source (existing server credentials via Secret vs. in-cluster Postgres operator — UNKNOWN).

## Open questions for plan

1. API-key bootstrap: pod exec / init-container job vs. upstream-friendly seed-from-file core change.
2. Module wiring: `replace ../` vs `go.work`.
3. Postgres source: operator-supplied admin Secret vs. bundled in-cluster Postgres for dev.
4. Ingress: which controller (ingress-nginx / Gateway API / Traefik) and wildcard TLS (cert-manager DNS-01?).
5. Rewrite goals G-02/G-04 and stale constraints before plan, or carry them as deltas.

ASSESSMENT COMPLETE
