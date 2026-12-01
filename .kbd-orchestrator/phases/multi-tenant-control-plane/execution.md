EXECUTION: multi-tenant-control-plane
Project: headscale
Date: 2026-11-10
Selected backend: openspec
Dispatched to: claude-code (lead session drives /kbd-apply; native team subagents implement)
Backend rationale: OpenSpec changes with strict-valid spec deltas already exist for all 7 changes; spec-backed traceability is required by G-01 and the adopted contract. Claude Code's native team agents were verified to launch during plan (spec-architect, 2026-11-10).
Backend entrypoint: `~/.claude/skills/kbd-apply/kbd-apply.sh begin-task|end-task <change> <id> …` driven by the lead; worker = Agent tool with subagent_type from the plan's assignment table
OpenSpec available: YES (managed runner, OpenSpec 1.17.0)
Source plan: .kbd-orchestrator/phases/multi-tenant-control-plane/plan.md
Contract: adopted-contract.json sha256 946014fad6996bb08558dd4ce12f037f614b4fa1b10e43d50391acc649ca0732 (decision contract-adoption-multi-tenant-control-plane-946014fa, supersedes …-48feb4b5 via signed amendment `review/plan/work/amend-contract.manifest.json{,.sig}`)
Selected method: VLBV (decision method-vlbv-multi-tenant-control-plane; explicit operator selection 2026-11-10). method-context: RESOLVED_REFERENCES, no policy conflicts.
Readiness gate: READY (2026-11-10)

## Operator approvals collected at dispatch (2026-11-10, Travis James)

- Boundary acceptance run: AUTHORIZED. The single post-implementation boundary packet may create k3d cluster `mtcp-e2e`, pull the listed images, run SC-1..SC-11, write evidence and delete the cluster without another question.
- Commits: feature branch `mtcp/multi-tenant-control-plane` (created), one local commit per completed change, paths limited to `controlplane/`, `deploy/`, `docs/multi-tenancy/`, `openspec/changes/<id>/`. No push. Go-style `package: description` messages.
- Contract amendment: signed with the operator's key (`~/.ssh/id_ed25519`, principal travis@tribehealthsolutions.com) on explicit operator instruction ("sign the contract amendment").

## VLBV rules applied to every worker

- No generated-code verification during generation: no `go build`, `go vet`, `go test`, `golangci-lint`, `kustomize build`, `kubectl --dry-run`, k3d/kind runs or other probes of the new code until all 7 changes are produced.
- Allowed as *generation* steps, not verification: `go mod tidy` / `go get` to produce go.mod/go.sum, `controller-gen` to emit deepcopy/CRD/RBAC output. Their failures are recorded as blockers, not treated as test signals.
- Task 4.1 (Envoy /ts2021 spike) probes third-party behaviour (stock headscale image + Envoy Gateway), not generated code. It is deferred to the boundary run unless documentation research settles the configuration; any design change it forces is escalated, never silently applied.
- Host policy conflict noted: the harness asks for `/verify` before every commit. The operator-selected VLBV method forbids verification before the boundary, so per-change commits are made without `/verify`; full verification runs once at the boundary before the final state is reported.

## Operator decisions during execute (2026-11-11, Travis James)

- Headscale image: build from this tree for the e2e run, pinned by digest; `--headscale-image` must not default to a released 0.29.x image (those serve the gRPC-gateway REST API, not the HTTP /api/v1 that gen/client/v1 targets). Code carry-over assigned to the change 4 worker. Recorded in provision-tenant-headscale-instance/design.md.
- Pre-auth keys: keep consumed keys; re-mint keys that expired unused. Recorded in the same design.md.

- Security fix scope (2026-11-11, after the 6.3 threat model): fix B1, H1–H3, M1–M7 in task 6.5; LOW findings documented only. Accepted risks: A2, A3, A5 (conditional on R1), A7, A8, A9, A10; conditional A1 (after B1), A4 (after M1), A6 (after M3). Recorded as KBD decision risk-acceptance-multi-tenant-control-plane.
- Harness (task 6.1–6.2, commit d9a1e326) open questions carried to the boundary: operator debug-log override for SC-7 admits; SC-6 control node left registered in bravo; failed cleanup counts as FAIL.

- After review 6.4 (2026-11-12): N1, N4, N7 added to the 6.5 fix list; contract amended (signed with the operator key on explicit instruction) to add SEC-1..SEC-8 — digest 2d31e402, decision contract-adoption-multi-tenant-control-plane-2d31e402; VLBV method decision re-bound (method-vlbv-multi-tenant-control-plane-2). H2 is implemented WITHOUT the proposed deny cache, because spec shared-derp "Admit-only caching" forbids caching denies; the per-Source rate limit, global in-flight cap, shuffled order, derper accept limits and replicas=2 remain.

- Docs ordering under VLBV (2026-11-12): change 7 tasks reference "the e2e transcript", which only exists after the single boundary run. Docs are written now from code, manifests and the harness (7.1) and cross-checked against the implementation (7.2); the cross-check against boundary evidence is part of the final boundary gate, and any drift found there is fixed before archive.

- 2026-11-12: operator-docs spec line corrected to the delivered pods/exec scope (per tenant namespace after the approved B1 fix); method references re-pinned as method-vlbv-multi-tenant-control-plane-4 (contract 42a0762c unchanged).
- Docs items awaiting boundary evidence (from 7.2): /ts2021 failure symptom, mint-key curl paths/fields, NetworkPolicy enforcement, connection-limit reconcile and capacity example numbers, admin-key replacement timing, metrics query scrapeability, manual tenant removal steps.

## Task 4.1 documentation research (2026-11-11, before change 4 dispatch)

Research only; no probe of generated code. The boundary run still exercises it (SC-1/SC-2 register real clients through the Gateway).

- Envoy Gateway `BackendTrafficPolicy.spec.httpUpgrade` is a list of `ProtocolUpgradeConfig`; omitting it means websocket only (https://gateway.envoyproxy.io/latest/api/extension_types/). Configure `httpUpgrade: [{type: websocket}, {type: tailscale-control-protocol}]` targeting the tenant HTTPRoutes or the Gateway. Do not combine it with `requestBuffer` (envoyproxy/gateway#8578: upgrades hang).
- headscale's reverse-proxy guide: Envoy needs an `upgrade_type` named `tailscale-control-protocol` (https://headscale.net/stable/ref/integration/reverse-proxy/).
- Field report (codefloe.com/ricochet/kubernetes-cluster): a shared h2/h3 wildcard Envoy gateway stripped the upgrade; they used a dedicated HTTP/1.1 gateway plus EnvoyPatchPolicy. Mitigation for change 4: the tenant listener offers ALPN `http/1.1` only (ClientTrafficPolicy `tls.alpnProtocols: [http/1.1]`, no HTTP/3), and EnvoyPatchPolicy stays the documented fallback.

## VLBV deviation log

- 2026-11-11, change 4 worker: ran `bash -n` on controlplane/hack/check-deploy.sh and a Python parse of check_rendered.py (syntax checks of new code). Self-reported; outcome clean; no other verification. Recorded as a deviation, not as evidence.

- 2026-11-12, 6.5 part A worker: ran `python3 -c ast.parse` on controlplane/hack/check_rendered.py (syntax check). Self-reported; recorded as a deviation, not evidence.
- 2026-11-12: SEC-2 oracle amended (signed, digest 42a0762c, decision contract-adoption-multi-tenant-control-plane-42a0762c; method re-bound as method-vlbv-multi-tenant-control-plane-3): namespace patch judged by admission dry-run refusal, can-i recorded.
- 6.5 part A found deploy/base/manager/config.yaml was referenced by the base kustomization but ignored by the root .gitignore (`config*.yaml`) and never committed; replaced by a configMapGenerator (M7).

- 2026-11-12 boundary: official e2e run 1 (evidence/20261112T212649Z) — SC-1..11 PASS, SEC-1..5 PASS, spike /ts2021 PASS, SEC-6 FAIL (product: derper -accept-connection-limit makes the pinned derper log.Fatal under flood → shared relay outage), SEC-7/8 NOT_EXERCISED (stop rule; passed in kept diagnostic run). Deviation from review-6.4 H2 item 5: the derper accept flags are removed (lead decision under the operator's "finish this off"); verified in pinned source cmd/derper/derper.go:563-580 and the Serve→log.Fatal path. Operator-side H2 bounds unchanged and held in the run (RSS ~35 MB, no restarts, fresh client served during the flood).
- Boundary repairs committed: 32b18637, b7dca70e, 267e261a, da43e128, b12ccbc0 (incl. product fix: podexec WebSocket→SPDY fallback never triggered on client-go v0.37 / k8s 1.35), plus the derper-flag removal.

## Recalled lessons that bind this dispatch

- Agent-run verification demos with recorded operator authorization → boundary run pre-authorized above.
- External integrations need at least one real-service test → SC scenarios use real Postgres, headscale, tailscale, Envoy and derper.
- Preserve production evidence in dated folders → evidence goes to `evidence/2026-…/` with a README; earlier folders are never overwritten.
- Collect approvals at dispatch → done above.
- Generated emitters and validators stay paired → controller-gen output is regenerated, never hand-edited.

EXECUTION SCOPE

- add-tenant-operator-foundation: Tenant CRD, operator skeleton, prefix allocator and module guardrails
- provision-tenant-database: Per-tenant Postgres database and role
- provision-tenant-headscale-instance: Render, run and bootstrap one headscale instance per tenant
- route-tenant-hostnames: Gateway API routing including /ts2021
- shared-derp-verify-fanout: Shared derper with control-plane /verify fan-out
- tenant-isolation-acceptance: E2E isolation harness, threat model and security review
- multi-tenancy-operator-docs: Operator documentation

DISPATCH CONTRACTS

One worker session per change implements that change's tasks in order; the lead opens task 1 with `begin-task` before dispatch and closes each task with `end-task` (opening the next) when the worker's report covers it. This is recorded honestly: task boundaries are reconciled after a single worker session, not one session per task.

- multi-tenant-control-plane / {add-tenant-operator-foundation 1–6, provision-tenant-database 1–4, provision-tenant-headscale-instance 1–6, route-tenant-hostnames 1–3, shared-derp-verify-fanout 1–3, tenant-isolation-acceptance 1,2,5} → Claude Code
  Assignment: plan.md Task model assignments, rows with role controlplane-engineer
  Entry: Agent tool, subagent_type=controlplane-engineer; cwd repo root; writes only controlplane/**, deploy/**, openspec/changes/<id>/ (non-task notes); skills per role manifest
  Concrete model: anthropic/claude-opus-5-5 (agent frontmatter `model: opus`); effort requested via prompt depth (no per-agent setting)
  Route: native; verified launch 2026-11-10 (spec-architect); controlplane-engineer first exercised at this dispatch
  Model rationale: Go operator code with concurrency and security edges; frontier coding model per plan
  Native alternative: anthropic/claude-sonnet-5-5 (not an automatic fallback)
  Prerequisites: Go 1.27.4 installed 2026-11-10; Docker for boundary only
  Handoff: return changed files, open questions and blockers to the lead; do not update task state
- multi-tenant-control-plane / tenant-isolation-acceptance / 3,4,6 → Claude Code
  Assignment: plan.md rows with role security-reviewer
  Entry: Agent tool, subagent_type=security-reviewer (read-only tools); findings written by the lead to .agent-team/findings/security/ from its report
  Concrete model: anthropic/claude-opus-5-5
  Route: native; dormant until every production change is complete (6.3 threat model may start once changes 1–5 exist)
  Native alternative: moonshot/k3.1-pro-highspeed via adversarial-review (not automatic)
  Prerequisites: complete implementation for 6.4/6.6
  Handoff: findings with severity and evidence to the lead
- multi-tenant-control-plane / multi-tenancy-operator-docs / 1,2 → Claude Code
  Assignment: plan.md rows with role docs-writer
  Entry: Agent tool, subagent_type=docs-writer; writes docs/multi-tenancy/**
  Concrete model: anthropic/claude-sonnet-5-5 (agent frontmatter `model: sonnet`)
  Route: native
  Native alternative: anthropic/claude-opus-5-5
  Prerequisites: e2e transcript from the boundary run
  Handoff: changed files and drift list to the lead
- multi-tenant-control-plane / (all) / final-review → liter-llm REST
  Assignment: plan.md final-review row
  Entry: adversarial-review dispatch-judge.sh --mode diff (per-run env override to k3.1-pro-highspeed)
  Concrete model: moonshot/k3.1-pro-highspeed
  Route: liter-llm :4000; verified 2026-11-10
  Prerequisites: models.toml still names k3.1-pro (override required)

APPROVAL GATES

- Envoy /ts2021 spike failure → stop and escalate to operator (no silent switch to ingress-nginx)
- Any core headscale change → spec amendment first (G-06)

FALLBACK CONDITIONS

- A worker cannot keep scope inside its change or returns no inspectable file list → lead re-scopes the change and re-dispatches
- Native subagent launch fails twice with the same error → stop and report (AGENTS.md fail-fast)

VERIFICATION REQUIREMENTS (boundary only, single run)

- `go build ./... && go test ./...`
- `cd controlplane && go build ./... && go vet ./... && go test ./...`
- `for d in deploy/base deploy/overlays/*/; do kustomize build "$d" >/dev/null || exit 1; done`
- `bash controlplane/hack/e2e/run.sh --cluster mtcp-e2e --evidence .kbd-orchestrator/phases/multi-tenant-control-plane/evidence/e2e.json`
- Then refine-validate, adversarial-review --mode diff, kbd-apply verify/archive per change

PROGRESS LEDGER

- [DONE] add-tenant-operator-foundation — claude-code/controlplane-engineer (commit dcbeebca, 45 files; CI workflow parked at controlplane/ci/controlplane.yml pending a location decision)
- [DONE] provision-tenant-database — claude-code/controlplane-engineer (commit 8ff8316b)
- [DONE] provision-tenant-headscale-instance — claude-code/controlplane-engineer
- [DONE] route-tenant-hostnames — claude-code/controlplane-engineer (commit 1a4b1db5)
- [DONE] shared-derp-verify-fanout — claude-code/controlplane-engineer (commit 5e841bab)
- [DONE] tenant-isolation-acceptance — claude-code/controlplane-engineer + security-reviewer (d9a1e326, 6e7ae92d, 541c28d9, 9644e40e)
- [DONE] multi-tenancy-operator-docs — claude-code/docs-writer (commit 7de493d5)

OUTPUTS

- NONE yet

BLOCKERS

- Phantom empty-ID change in canonical state (complete, no work). 2026-11-12: on operator instruction, `prometheus kbd change repair-identity` was attempted (resolution folding it into multi-tenancy-operator-docs as cancelled tasks phantom-0/phantom-1, digests from inspect-identity). Refused by the runtime: "source \"\" embedded ID \"\" does not establish target identity" — repair-identity only merges aliases of one identity. Journal unchanged. No CLI path deletes a completed change; the entry remains and must be excluded from counts in reflect/certification.

PLANNED REFLECTION INPUTS

- evidence/<date>/e2e.json and README; review/<change>/findings.json; .agent-team/findings/security/; per-change commit SHAs; VLBV generation-vs-verification log; spike outcome for /ts2021

## Execute completion (2026-11-13)

- Implementation: 7/7 real changes (phantom empty-ID entry voided by decision void-phantom-change-multi-tenant-control-plane).
- Evidence: official boundary run 3 PASS — evidence/20261113T080854Z (SC-1..11, SEC-1..8, spike /ts2021, restores, evidenceScan, cleanup). Earlier official runs: 20261112T212649Z (SEC-6 FAIL → derper accept flags removed), 20261112T214429Z (PASS before final-review fixes).
- Unit/integration: controlplane build/vet, make test (12/12), test-postgres, test-race, check-deploy renders PASS. Root module PASS except TestAPIv2/TSCLI BLOCKED (environment: nix tscli).
- Final review: review/final/receipt.json — PASS after fixes (fcbe64f6); triage in review/final/triage.md; 2 slices harness-native.
- verify: all 7 PASS; archive: all 7 archived 2026-11-13; canonical specs in openspec/specs/.
- Commits on mtcp/multi-tenant-control-plane through 99663b47 + archive commit; not pushed.

EXECUTE COMPLETE
