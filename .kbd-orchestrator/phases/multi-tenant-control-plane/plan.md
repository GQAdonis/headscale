PLAN: multi-tenant-control-plane
Project: headscale
Date: 2026-11-10
OpenSpec available: YES (managed runner, OpenSpec 1.17.0)
Changes to implement: 7

## Operator decisions (2026-11-10, Travis James)

1a API key via `headscale apikeys create` exec in the tenant pod · 2a `replace => ../` · 3a operator-supplied Postgres admin Secret + dev single-instance overlay · 4b Gateway API + Envoy Gateway + cert-manager DNS-01 · 5a goals/constraints rewritten (done at plan time) · 6a per-tenant metrics (scrapeable + tenant label) · 7a deployed derper + control-plane /verify fan-out · 8a disjoint /22 per tenant from 100.64.0.0/10. Base domain: `know-me.tools` (server `<t>.know-me.tools`, MagicDNS `<t>.ts.know-me.tools`, reserved names derp/api/ts/www/auth/admin/controlplane).

## Prior context cited

- Lesson: "Require spec deltas before accepting /kbd-plan OpenSpec changes" → every change below names a spec capability and ships `specs/<capability>/spec.md`; `openspec validate --strict` gates emission.
- Lesson: "Include plan amendments in reviewer and judge packets" → any amendment is merged into this file, never kept as a side note, so the adversarial packet sees current criteria.
- Lesson (agent-team-creator): native team discovery/invocation is unverified → worker routes below are `configured, unverified`; the first execute dispatch must confirm the subagent actually launches before relying on parallel delegation.
- Lesson (user): verification demos are agent-run with recorded operator authorization → SC-1..SC-11 run in the agent-run boundary packet; no operator hands required except DNS-01 provider credentials for prod (not exercised this phase).
- Assess handoff: the round-2 review findings (overlapping IPs, shared DERP) were addressed without a re-vet; decisions 8a and 7a resolve them here, and the SC-5/SC-7 oracles exercise them.

## Scope cuts and trade-offs

- Deferred: tenant upgrade, backup/restore, suspend, delete (finalizer blocks deletion and reports DeletionNotSupported), self-service API, SQLite, non-k8s runtimes, dashboards/alerts, API-key rotation schedule, drift recovery (V5).
- The operator needs cluster-wide `pods/exec` (RBAC cannot scope by namespace prefix) because of decision 1a. That is a known privilege cost, which the threat model must accept or mitigate; option 1b would have removed it.
- /ts2021 through Envoy Gateway is UNPROVEN: Envoy upgrades only websocket by default. Task 4.1 is a spike whose failure stops the change and escalates to the operator rather than silently switching to ingress-nginx.
- Production DNS-01 needs a DNS provider and credentials that the operator has not named. G-03 was amended at plan time: this phase ships a DNS-01 ClusterIssuer template (unvalidated) and exercises only the dev self-signed CA path; real DNS-01 issuance is NOT_EXERCISED.
- Tenants per cluster are unknown; the /22 size is a constant in the allocator (≈4096 tenants × 1022 nodes) and is easy to change before the first tenant exists, but not afterwards.
- Execution prerequisite: Go ≥ 1.27.3 (local go1.27.1 with GOTOOLCHAIN=local). Install it or use `nix develop` before `/kbd-execute`.

## Adversarial review

Round 1 (judge moonshot/k3.1-pro-highspeed via liter-llm :4000, 2026-11-10): BLOCK, 1 CRITICAL + 5 WARNING; sycophancy screen PASS (0.0). All six are addressed in this revision: SC-7 now runs through the deployed derper with DERP-only clients and a derper-side denial control (CRITICAL); G-03 amended to a dev-only TLS path plus an unvalidated DNS-01 template; bravo-c2 added so SC-5's control is real; SC-8's negative control replaced; security remediation and re-review tasks 6.5/6.6 added; the 40-character name limit and derived-identifier rules stated in change 1. Findings: `review/plan/findings.round1.json`.

Round 2 (same judge, re-vet of the revision): BLOCK, 1 CRITICAL + 2 WARNING; sycophancy screen PASS (0.0). Findings: `review/plan/findings.round2.json`.

### Unresolved review findings

The two-round cap is reached. These round-2 findings are addressed in this revision but **not re-vetted by the judge**; execute must treat them as open until the boundary packet exercises them:

- CRITICAL: the e2e DNS sent derp.know-me.tools to the Gateway. Fixed: CoreDNS maps tenant hostnames to the Gateway and derp.know-me.tools to the derper Service; SC-7 asserts the resolution and a derper /derp/probe answer. Production needs a separate derp.know-me.tools record to the derper LoadBalancer (docs task 7.1).
- WARNING: no decision table for mixed /verify responses. Fixed in task 5.1: any admit wins, otherwise any timeout/error denies (fail closed), with unit tests for each combination.
- WARNING: evidence freshness ignored operator/derper changes. Fixed: controlplane/deploy tree hash, derper and infra versions added to the keys, and the boundary packet re-runs after remediation.

## Canonical state note (registration incident, 2026-11-10)

A registration loop briefly read from a missing file and registered one change with an empty ID ("") and two blank tasks (0, 1). Both tasks were cancelled; the runtime then auto-completed the empty change and refuses Complete → Cancelled. It represents no work and must not be counted as delivered. Removing it needs the signed `prometheus kbd change repair-identity`, which is left as an operator decision. The 7 real changes and 30 tasks were then registered with input guards (IDs = `kbd-apply list` ordinals).

CHANGE LIST (ordered)
1. add-tenant-operator-foundation: Tenant CRD, operator skeleton, prefix allocator and module guardrails
   - Scope: controlplane module | CRD | deploy/base | CI
   - Depends on: NONE
   - Recommended agent: claude-code (controlplane-engineer)
   - Est. complexity: L
   - Complexity score: High
   - Model class: frontier
   - Customer value: HIGH
   - Goals: G-01, G-02, G-04, G-05; spec delta: `tenant-model`
   - Details: Create the controlplane/ Go module (replace => ../) with a controller-runtime manager, the cluster-scoped Tenant v1alpha1 CRD (lowercase DNS-label names of at most 40 characters, so `tenant-<name>` stays a valid namespace and `hs_<name>` (hyphens mapped to underscores) a valid Postgres identifier; reserved-name denylist; CEL validation) and a reconciler that creates namespace tenant-<name>. Allocate a disjoint IPv4 /22 from 100.64.0.0/10 and IPv6 /64 from fd7a:115c:a1e0::/48 through a ConfigMap ledger written with optimistic concurrency. Deletion is unsupported this phase: a finalizer holds the Tenant and reports DeletionNotSupported. Ship deploy/base (CRD, RBAC, operator Deployment, default-deny NetworkPolicy) and the module-scoped CI job.

2. provision-tenant-database: Per-tenant Postgres database and role on the operator-supplied server
   - Scope: controlplane reconciler | Postgres | deploy/overlays/dev
   - Depends on: add-tenant-operator-foundation
   - Recommended agent: claude-code (controlplane-engineer)
   - Est. complexity: M
   - Complexity score: Medium
   - Model class: frontier
   - Customer value: HIGH
   - Goals: G-02, G-05, G-07; spec delta: `tenant-database`
   - Details: Read the Postgres admin credentials from an operator-configured Secret reference, then idempotently create role and database hs_<tenant> with a random password, REVOKE CONNECT FROM PUBLIC, and write a headscale-db Secret into the tenant namespace. The dev overlay runs a single Postgres StatefulSet whose credentials a hack script generates at install time, so no Secret data is committed.

3. provision-tenant-headscale-instance: Render, run and bootstrap one headscale instance per tenant
   - Scope: controlplane reconciler | headscale config | API client | metrics
   - Depends on: add-tenant-operator-foundation, provision-tenant-database
   - Recommended agent: claude-code (controlplane-engineer)
   - Est. complexity: L
   - Complexity score: High
   - Model class: frontier
   - Customer value: HIGH
   - Goals: G-02, G-04, G-06; spec delta: `tenant-instance`
   - Details: Render headscale config with server_url https://<t>.know-me.tools, dns.base_domain <t>.ts.know-me.tools, the tenant's prefixes, Postgres from the tenant Secret (HEADSCALE_ env), metrics on :9090 and the shared DERP map. Run it as a Deployment with a PVC for the noise key, then bootstrap the admin API key by exec'ing `headscale apikeys create` in the pod (decision 1a) into a headscale-admin Secret. Through gen/client/v1, create the tenant user and a pre-auth key in a Secret referenced from status. The metrics Service carries a tenant=<name> label, with an optional ServiceMonitor component.

4. route-tenant-hostnames: Gateway API routing of <tenant>.know-me.tools including /ts2021
   - Scope: deploy gateway | controlplane HTTPRoute | cert-manager
   - Depends on: provision-tenant-headscale-instance
   - Recommended agent: claude-code (controlplane-engineer)
   - Est. complexity: M
   - Complexity score: High
   - Model class: frontier
   - Customer value: HIGH
   - Goals: G-03, G-05; spec delta: `tenant-routing`
   - Details: First, spike whether Envoy Gateway forwards the `Upgrade: tailscale-control-protocol` handshake on /ts2021. Envoy allows only websocket upgrades by default, so this may need a policy or EnvoyPatchPolicy. If it cannot be made to work, stop and escalate to the operator (fallback is decision 4a, ingress-nginx). Then ship a shared Gateway with a *.know-me.tools wildcard Certificate (cert-manager DNS-01 in prod, self-signed CA in dev) and have the reconciler emit one HTTPRoute per tenant.

5. shared-derp-verify-fanout: Shared derper with control-plane /verify fan-out
   - Scope: controlplane HTTP endpoint | deploy derper | tenant DERP map
   - Depends on: provision-tenant-headscale-instance
   - Recommended agent: claude-code (controlplane-engineer)
   - Est. complexity: M
   - Complexity score: High
   - Model class: frontier
   - Customer value: MEDIUM
   - Goals: G-05, G-07; spec delta: `shared-derp`
   - Details: Serve POST /verify in the operator (derper -verify-client-url, DERPAdmitClientRequest/Response) and fan out concurrently to each Ready tenant's headscale POST /verify (hscontrol/app.go:546). Allow if any tenant admits; fail closed on timeout or error. Deploy a derper at derp.know-me.tools with its own cert-manager certificate, a LoadBalancer for 443/tcp and 3478/udp, and -verify-client-url-fail-open=false. Tenant configs use a derp.paths map pointing at it, with the public DERP map disabled.

6. tenant-isolation-acceptance: End-to-end isolation harness, threat model and security review
   - Scope: e2e harness | security findings
   - Depends on: route-tenant-hostnames, shared-derp-verify-fanout
   - Recommended agent: claude-code (controlplane-engineer, security-reviewer)
   - Est. complexity: L
   - Complexity score: High
   - Model class: frontier
   - Customer value: HIGH
   - Goals: G-04, G-07; spec delta: `tenant-isolation-acceptance`
   - Details: Ship controlplane/hack/e2e/run.sh. It brings up a k3d cluster with cert-manager, Envoy Gateway and the dev overlay, creates tenants alpha and bravo, joins two tailscale clients to each of alpha and bravo with TS_DEBUG_ALWAYS_USE_DERP=1, so peer traffic must relay through the shared derper (CoreDNS maps tenant hostnames *.know-me.tools to the Gateway, and derp.know-me.tools explicitly to the derper Service, never the Gateway), then runs scenarios SC-1..SC-11 and writes JSON evidence. The security-reviewer writes the tenant-isolation threat model and reviews the complete implementation, then the builder remediates blocking findings and the security reviewer re-reviews them. The change closes only with zero open blocking findings.

7. multi-tenancy-operator-docs: Operator documentation in docs/multi-tenancy/
   - Scope: docs
   - Depends on: tenant-isolation-acceptance
   - Recommended agent: claude-code (docs-writer)
   - Est. complexity: M
   - Complexity score: Low
   - Model class: medium
   - Customer value: MEDIUM
   - Goals: G-08; spec delta: `operator-docs`
   - Details: Write the architecture overview, install prerequisites (DNS-01 provider, wildcard DNS, LoadBalancer), tenant creation, DERP, metrics, deferred lifecycle limitations (no upgrade, backup, suspend or delete; finalizer behaviour) and troubleshooting. Every command is taken from the e2e harness transcript.

TASK MODEL ASSIGNMENTS

Backend task IDs are the per-change ordinals printed by `kbd-apply list <change>`; the bracketed number in Requirements is the tasks.md display number.

Harness: Claude Code 2.1.321 (lead session claude-opus-5-5). Native team agents in `.claude/agents/` declare `model: opus` (docs-writer `sonnet`). Evidence dated 2026-11-10: frontmatter read in this session; Kimi k3.1-pro-highspeed completed two adversarial-review dispatches through liter-llm `localhost:4000` on 2026-11-10 (k3.1-pro timed out with 524). Native launch verified 2026-11-10: the spec-architect subagent launched during this plan stage. Reasoning effort: per-subagent effort is not exposed in Claude Code agent frontmatter, so the value below is the requested intensity, applied through prompt depth (`unsupported as a setting`).

| Phase path | Change ID | Backend task ID | Requirements | Provider/model | Reasoning effort | Rationale and dated evidence | Harness and route | Worker launch and handoff | Native alternative | Availability and verification | Prerequisites |
|---|---|---|---|---|---|---|---|---|---|---|---|
| multi-tenant-control-plane | add-tenant-operator-foundation | 1 | [1.1] new module layout; go.mod/MVS interplay with root; tools: go, controller-gen | anthropic/claude-opus-5-5 | high (requested) | Go operator code with concurrency/security edges; frontier coding model, 2026-11-10 team config | Claude Code native | Claude Code Agent tool, subagent_type=controlplane-engineer; cwd repo root; scope add-tenant-operator-foundation task 1.1; skills per role manifest; result → openspec/changes/add-tenant-operator-foundation/ + execution.md | anthropic/claude-sonnet-5-5 | configured; native team subagent launch verified 2026-11-10 (spec-architect); this role not yet exercised | Go ≥1.27.3 |
| multi-tenant-control-plane | add-tenant-operator-foundation | 2 | [1.2] API design, CEL validation; moderate context | anthropic/claude-opus-5-5 | high (requested) | Go operator code with concurrency/security edges; frontier coding model, 2026-11-10 team config | Claude Code native | Claude Code Agent tool, subagent_type=controlplane-engineer; cwd repo root; scope add-tenant-operator-foundation task 1.2; skills per role manifest; result → openspec/changes/add-tenant-operator-foundation/ + execution.md | anthropic/claude-sonnet-5-5 | configured; native team subagent launch verified 2026-11-10 (spec-architect); this role not yet exercised | Go ≥1.27.3 |
| multi-tenant-control-plane | add-tenant-operator-foundation | 3 | [1.3] concurrency correctness; IP math; high uncertainty | anthropic/claude-opus-5-5 | high (requested) | Go operator code with concurrency/security edges; frontier coding model, 2026-11-10 team config | Claude Code native | Claude Code Agent tool, subagent_type=controlplane-engineer; cwd repo root; scope add-tenant-operator-foundation task 1.3; skills per role manifest; result → openspec/changes/add-tenant-operator-foundation/ + execution.md | anthropic/claude-sonnet-5-5 | configured; native team subagent launch verified 2026-11-10 (spec-architect); this role not yet exercised | Go ≥1.27.3 |
| multi-tenant-control-plane | add-tenant-operator-foundation | 4 | [1.4] controller-runtime semantics, envtest | anthropic/claude-opus-5-5 | high (requested) | Go operator code with concurrency/security edges; frontier coding model, 2026-11-10 team config | Claude Code native | Claude Code Agent tool, subagent_type=controlplane-engineer; cwd repo root; scope add-tenant-operator-foundation task 1.4; skills per role manifest; result → openspec/changes/add-tenant-operator-foundation/ + execution.md | anthropic/claude-sonnet-5-5 | configured; native team subagent launch verified 2026-11-10 (spec-architect); this role not yet exercised | Go ≥1.27.3 |
| multi-tenant-control-plane | add-tenant-operator-foundation | 5 | [1.5] RBAC scoping; YAML; kustomize build | anthropic/claude-opus-5-5 | medium (requested) | Go operator code with concurrency/security edges; frontier coding model, 2026-11-10 team config | Claude Code native | Claude Code Agent tool, subagent_type=controlplane-engineer; cwd repo root; scope add-tenant-operator-foundation task 1.5; skills per role manifest; result → openspec/changes/add-tenant-operator-foundation/ + execution.md | anthropic/claude-sonnet-5-5 | configured; native team subagent launch verified 2026-11-10 (spec-architect); this role not yet exercised | Go ≥1.27.3 |
| multi-tenant-control-plane | add-tenant-operator-foundation | 6 | [1.6] CI YAML; tool pinning | anthropic/claude-opus-5-5 | medium (requested) | Go operator code with concurrency/security edges; frontier coding model, 2026-11-10 team config | Claude Code native | Claude Code Agent tool, subagent_type=controlplane-engineer; cwd repo root; scope add-tenant-operator-foundation task 1.6; skills per role manifest; result → openspec/changes/add-tenant-operator-foundation/ + execution.md | anthropic/claude-sonnet-5-5 | configured; native team subagent launch verified 2026-11-10 (spec-architect); this role not yet exercised | Go ≥1.27.3 |
| multi-tenant-control-plane | provision-tenant-database | 1 | [2.1] SQL injection safety; idempotence | anthropic/claude-opus-5-5 | high (requested) | Go operator code with concurrency/security edges; frontier coding model, 2026-11-10 team config | Claude Code native | Claude Code Agent tool, subagent_type=controlplane-engineer; cwd repo root; scope provision-tenant-database task 2.1; skills per role manifest; result → openspec/changes/provision-tenant-database/ + execution.md | anthropic/claude-sonnet-5-5 | configured; native team subagent launch verified 2026-11-10 (spec-architect); this role not yet exercised | Go ≥1.27.3 |
| multi-tenant-control-plane | provision-tenant-database | 2 | [2.2] reconciler status handling | anthropic/claude-opus-5-5 | medium (requested) | Go operator code with concurrency/security edges; frontier coding model, 2026-11-10 team config | Claude Code native | Claude Code Agent tool, subagent_type=controlplane-engineer; cwd repo root; scope provision-tenant-database task 2.2; skills per role manifest; result → openspec/changes/provision-tenant-database/ + execution.md | anthropic/claude-sonnet-5-5 | configured; native team subagent launch verified 2026-11-10 (spec-architect); this role not yet exercised | Go ≥1.27.3 |
| multi-tenant-control-plane | provision-tenant-database | 3 | [2.3] YAML; shell | anthropic/claude-opus-5-5 | medium (requested) | Go operator code with concurrency/security edges; frontier coding model, 2026-11-10 team config | Claude Code native | Claude Code Agent tool, subagent_type=controlplane-engineer; cwd repo root; scope provision-tenant-database task 2.3; skills per role manifest; result → openspec/changes/provision-tenant-database/ + execution.md | anthropic/claude-sonnet-5-5 | configured; native team subagent launch verified 2026-11-10 (spec-architect); this role not yet exercised | Go ≥1.27.3 |
| multi-tenant-control-plane | provision-tenant-database | 4 | [2.4] isolation proof; docker-backed test | anthropic/claude-opus-5-5 | high (requested) | Go operator code with concurrency/security edges; frontier coding model, 2026-11-10 team config | Claude Code native | Claude Code Agent tool, subagent_type=controlplane-engineer; cwd repo root; scope provision-tenant-database task 2.4; skills per role manifest; result → openspec/changes/provision-tenant-database/ + execution.md | anthropic/claude-sonnet-5-5 | configured; native team subagent launch verified 2026-11-10 (spec-architect); this role not yet exercised | Go ≥1.27.3 |
| multi-tenant-control-plane | provision-tenant-headscale-instance | 1 | [3.1] headscale config semantics; cannot import hscontrol | anthropic/claude-opus-5-5 | high (requested) | Go operator code with concurrency/security edges; frontier coding model, 2026-11-10 team config | Claude Code native | Claude Code Agent tool, subagent_type=controlplane-engineer; cwd repo root; scope provision-tenant-headscale-instance task 3.1; skills per role manifest; result → openspec/changes/provision-tenant-headscale-instance/ + execution.md | anthropic/claude-sonnet-5-5 | configured; native team subagent launch verified 2026-11-10 (spec-architect); this role not yet exercised | Go ≥1.27.3 |
| multi-tenant-control-plane | provision-tenant-headscale-instance | 2 | [3.2] k8s objects; security context | anthropic/claude-opus-5-5 | medium (requested) | Go operator code with concurrency/security edges; frontier coding model, 2026-11-10 team config | Claude Code native | Claude Code Agent tool, subagent_type=controlplane-engineer; cwd repo root; scope provision-tenant-headscale-instance task 3.2; skills per role manifest; result → openspec/changes/provision-tenant-headscale-instance/ + execution.md | anthropic/claude-sonnet-5-5 | configured; native team subagent launch verified 2026-11-10 (spec-architect); this role not yet exercised | Go ≥1.27.3 |
| multi-tenant-control-plane | provision-tenant-headscale-instance | 3 | [3.3] client-go remotecommand; credential handling | anthropic/claude-opus-5-5 | high (requested) | Go operator code with concurrency/security edges; frontier coding model, 2026-11-10 team config | Claude Code native | Claude Code Agent tool, subagent_type=controlplane-engineer; cwd repo root; scope provision-tenant-headscale-instance task 3.3; skills per role manifest; result → openspec/changes/provision-tenant-headscale-instance/ + execution.md | anthropic/claude-sonnet-5-5 | configured; native team subagent launch verified 2026-11-10 (spec-architect); this role not yet exercised | Go ≥1.27.3 |
| multi-tenant-control-plane | provision-tenant-headscale-instance | 4 | [3.4] generated client usage; idempotence | anthropic/claude-opus-5-5 | high (requested) | Go operator code with concurrency/security edges; frontier coding model, 2026-11-10 team config | Claude Code native | Claude Code Agent tool, subagent_type=controlplane-engineer; cwd repo root; scope provision-tenant-headscale-instance task 3.4; skills per role manifest; result → openspec/changes/provision-tenant-headscale-instance/ + execution.md | anthropic/claude-sonnet-5-5 | configured; native team subagent launch verified 2026-11-10 (spec-architect); this role not yet exercised | Go ≥1.27.3 |
| multi-tenant-control-plane | provision-tenant-headscale-instance | 5 | [3.5] YAML | anthropic/claude-opus-5-5 | low (requested) | Go operator code with concurrency/security edges; frontier coding model, 2026-11-10 team config | Claude Code native | Claude Code Agent tool, subagent_type=controlplane-engineer; cwd repo root; scope provision-tenant-headscale-instance task 3.5; skills per role manifest; result → openspec/changes/provision-tenant-headscale-instance/ + execution.md | anthropic/claude-sonnet-5-5 | configured; native team subagent launch verified 2026-11-10 (spec-architect); this role not yet exercised | Go ≥1.27.3 |
| multi-tenant-control-plane | provision-tenant-headscale-instance | 6 | [3.6] test doubles for exec and API | anthropic/claude-opus-5-5 | high (requested) | Go operator code with concurrency/security edges; frontier coding model, 2026-11-10 team config | Claude Code native | Claude Code Agent tool, subagent_type=controlplane-engineer; cwd repo root; scope provision-tenant-headscale-instance task 3.6; skills per role manifest; result → openspec/changes/provision-tenant-headscale-instance/ + execution.md | anthropic/claude-sonnet-5-5 | configured; native team subagent launch verified 2026-11-10 (spec-architect); this role not yet exercised | Go ≥1.27.3 |
| multi-tenant-control-plane | route-tenant-hostnames | 1 | [4.1] high uncertainty; Envoy upgrade_configs; may change design | anthropic/claude-opus-5-5 | high (requested) | Go operator code with concurrency/security edges; frontier coding model, 2026-11-10 team config | Claude Code native | Claude Code Agent tool, subagent_type=controlplane-engineer; cwd repo root; scope route-tenant-hostnames task 4.1; skills per role manifest; result → openspec/changes/route-tenant-hostnames/ + execution.md | anthropic/claude-sonnet-5-5 | configured; native team subagent launch verified 2026-11-10 (spec-architect); this role not yet exercised | Go ≥1.27.3; k3d/docker running (k3d, kind, kubectl, helm, kustomize found on PATH 2026-11-10) |
| multi-tenant-control-plane | route-tenant-hostnames | 2 | [4.2] Gateway API; cert-manager | anthropic/claude-opus-5-5 | medium (requested) | Go operator code with concurrency/security edges; frontier coding model, 2026-11-10 team config | Claude Code native | Claude Code Agent tool, subagent_type=controlplane-engineer; cwd repo root; scope route-tenant-hostnames task 4.2; skills per role manifest; result → openspec/changes/route-tenant-hostnames/ + execution.md | anthropic/claude-sonnet-5-5 | configured; native team subagent launch verified 2026-11-10 (spec-architect); this role not yet exercised | Go ≥1.27.3 |
| multi-tenant-control-plane | route-tenant-hostnames | 3 | [4.3] envtest | anthropic/claude-opus-5-5 | medium (requested) | Go operator code with concurrency/security edges; frontier coding model, 2026-11-10 team config | Claude Code native | Claude Code Agent tool, subagent_type=controlplane-engineer; cwd repo root; scope route-tenant-hostnames task 4.3; skills per role manifest; result → openspec/changes/route-tenant-hostnames/ + execution.md | anthropic/claude-sonnet-5-5 | configured; native team subagent launch verified 2026-11-10 (spec-architect); this role not yet exercised | Go ≥1.27.3 |
| multi-tenant-control-plane | shared-derp-verify-fanout | 1 | [5.1] security-critical; concurrency | anthropic/claude-opus-5-5 | high (requested) | Go operator code with concurrency/security edges; frontier coding model, 2026-11-10 team config | Claude Code native | Claude Code Agent tool, subagent_type=controlplane-engineer; cwd repo root; scope shared-derp-verify-fanout task 5.1; skills per role manifest; result → openspec/changes/shared-derp-verify-fanout/ + execution.md | anthropic/claude-sonnet-5-5 | configured; native team subagent launch verified 2026-11-10 (spec-architect); this role not yet exercised | Go ≥1.27.3 |
| multi-tenant-control-plane | shared-derp-verify-fanout | 2 | [5.2] YAML; derper flags | anthropic/claude-opus-5-5 | medium (requested) | Go operator code with concurrency/security edges; frontier coding model, 2026-11-10 team config | Claude Code native | Claude Code Agent tool, subagent_type=controlplane-engineer; cwd repo root; scope shared-derp-verify-fanout task 5.2; skills per role manifest; result → openspec/changes/shared-derp-verify-fanout/ + execution.md | anthropic/claude-sonnet-5-5 | configured; native team subagent launch verified 2026-11-10 (spec-architect); this role not yet exercised | Go ≥1.27.3 |
| multi-tenant-control-plane | shared-derp-verify-fanout | 3 | [5.3] config | anthropic/claude-opus-5-5 | medium (requested) | Go operator code with concurrency/security edges; frontier coding model, 2026-11-10 team config | Claude Code native | Claude Code Agent tool, subagent_type=controlplane-engineer; cwd repo root; scope shared-derp-verify-fanout task 5.3; skills per role manifest; result → openspec/changes/shared-derp-verify-fanout/ + execution.md | anthropic/claude-sonnet-5-5 | configured; native team subagent launch verified 2026-11-10 (spec-architect); this role not yet exercised | Go ≥1.27.3 |
| multi-tenant-control-plane | tenant-isolation-acceptance | 1 | [6.1] multi-system orchestration; shell | anthropic/claude-opus-5-5 | high (requested) | Go operator code with concurrency/security edges; frontier coding model, 2026-11-10 team config | Claude Code native | Claude Code Agent tool, subagent_type=controlplane-engineer; cwd repo root; scope tenant-isolation-acceptance task 6.1; skills per role manifest; result → openspec/changes/tenant-isolation-acceptance/ + execution.md | anthropic/claude-sonnet-5-5 | configured; native team subagent launch verified 2026-11-10 (spec-architect); this role not yet exercised | Go ≥1.27.3; k3d/docker running (k3d, kind, kubectl, helm, kustomize found on PATH 2026-11-10) |
| multi-tenant-control-plane | tenant-isolation-acceptance | 2 | [6.2] oracle correctness | anthropic/claude-opus-5-5 | high (requested) | Go operator code with concurrency/security edges; frontier coding model, 2026-11-10 team config | Claude Code native | Claude Code Agent tool, subagent_type=controlplane-engineer; cwd repo root; scope tenant-isolation-acceptance task 6.2; skills per role manifest; result → openspec/changes/tenant-isolation-acceptance/ + execution.md | anthropic/claude-sonnet-5-5 | configured; native team subagent launch verified 2026-11-10 (spec-architect); this role not yet exercised | Go ≥1.27.3 |
| multi-tenant-control-plane | tenant-isolation-acceptance | 3 | [6.3] independent security reasoning | anthropic/claude-opus-5-5 | high (requested) | Independent security reasoning; read-only tools; separate context from builders | Claude Code native | Claude Code Agent tool, subagent_type=security-reviewer (read-only); cwd repo root; scope tenant-isolation-acceptance task 6.3; skills per role manifest; result → openspec/changes/tenant-isolation-acceptance/ + execution.md | moonshot/k3.1-pro-highspeed via adversarial-review | configured; native team subagent launch verified 2026-11-10 (spec-architect); this role not yet exercised | none |
| multi-tenant-control-plane | tenant-isolation-acceptance | 4 | [6.4] independence from builders | anthropic/claude-opus-5-5 | high (requested) | Independent security reasoning; read-only tools; separate context from builders | Claude Code native | Claude Code Agent tool, subagent_type=security-reviewer (read-only); cwd repo root; scope tenant-isolation-acceptance task 6.4; skills per role manifest; result → openspec/changes/tenant-isolation-acceptance/ + execution.md | moonshot/k3.1-pro-highspeed via adversarial-review | configured; native team subagent launch verified 2026-11-10 (spec-architect); this role not yet exercised | complete implementation boundary |
| multi-tenant-control-plane | tenant-isolation-acceptance | 5 | [6.5] targeted fixes; may touch any change's code | anthropic/claude-opus-5-5 | high (requested) | Go operator code with concurrency/security edges; frontier coding model, 2026-11-10 team config | Claude Code native | Claude Code Agent tool, subagent_type=controlplane-engineer; cwd repo root; scope tenant-isolation-acceptance task 6.5; skills per role manifest; result → openspec/changes/tenant-isolation-acceptance/ + execution.md | anthropic/claude-sonnet-5-5 | configured; native team subagent launch verified 2026-11-10 (spec-architect); this role not yet exercised | Go ≥1.27.3 |
| multi-tenant-control-plane | tenant-isolation-acceptance | 6 | [6.6] independence; one batched correction cycle | anthropic/claude-opus-5-5 | high (requested) | Independent security reasoning; read-only tools; separate context from builders | Claude Code native | Claude Code Agent tool, subagent_type=security-reviewer (read-only); cwd repo root; scope tenant-isolation-acceptance task 6.6; skills per role manifest; result → openspec/changes/tenant-isolation-acceptance/ + execution.md | moonshot/k3.1-pro-highspeed via adversarial-review | configured; native team subagent launch verified 2026-11-10 (spec-architect); this role not yet exercised | none |
| multi-tenant-control-plane | multi-tenancy-operator-docs | 1 | [7.1] accuracy to delivered behaviour | anthropic/claude-sonnet-5-5 | medium (requested) | Prose accuracy against evidence; sonnet adequate and cheaper (team config 2026-11-10) | Claude Code native | Claude Code Agent tool, subagent_type=docs-writer; cwd repo root; scope multi-tenancy-operator-docs task 7.1; skills per role manifest; result → openspec/changes/multi-tenancy-operator-docs/ + execution.md | anthropic/claude-opus-5-5 | configured; native team subagent launch verified 2026-11-10 (spec-architect); this role not yet exercised | none |
| multi-tenant-control-plane | multi-tenancy-operator-docs | 2 | [7.2] verification reading | anthropic/claude-sonnet-5-5 | medium (requested) | Prose accuracy against evidence; sonnet adequate and cheaper (team config 2026-11-10) | Claude Code native | Claude Code Agent tool, subagent_type=docs-writer; cwd repo root; scope multi-tenancy-operator-docs task 7.2; skills per role manifest; result → openspec/changes/multi-tenancy-operator-docs/ + execution.md | anthropic/claude-opus-5-5 | configured; native team subagent launch verified 2026-11-10 (spec-architect); this role not yet exercised | none |
| multi-tenant-control-plane | (all) | final-review | Independent diff review of the cumulative change set vs. contract | moonshot/k3.1-pro-highspeed | n/a | Cross-model independence from claude builders; dispatch verified 2026-11-10 | liter-llm REST :4000 | adversarial-review --mode diff; packet only; findings → review/<change>/findings.json | Claude Code reviewer subagent (opus, read-only) | verified (2 dispatches 2026-11-10) | needs per-run env override until models.toml judge is changed to k3.1-pro-highspeed |

EXECUTION ROUND ORDER
Round 1: add-tenant-operator-foundation (task 4.1 spike may run in parallel; it needs only stock headscale + Envoy Gateway on k3d)
Round 2: provision-tenant-database
Round 3: provision-tenant-headscale-instance
Round 4 (parallel): route-tenant-hostnames, shared-derp-verify-fanout
Round 5: tenant-isolation-acceptance (6.3 threat model may start at Round 4; 6.4 review only after the complete implementation)
Round 6: multi-tenancy-operator-docs

## Contract binding

Contract: `.kbd-orchestrator/phases/multi-tenant-control-plane/adopted-contract.json` (digest recorded by kbd-contract-adopt.sh; see handoff identity). Scenario → owner task:

| Scenario | Name | Owner task | Oracle | Negative control |
|---|---|---|---|---|
| SC-1 | Tenant create converges | provision-tenant-headscale-instance/4 (tasks.md 3.4) | kubectl get tenant alpha -o json: Ready=True, hostname alpha.know-me.tools, ipv4Prefix inside 100.64.0.0/10, preAuthKeySecret set; GET https://alpha.know-me.tools/api/v1/health with the admin key returns 200 | A Tenant named 'derp' (reserved) is rejected at admission and never becomes Ready |
| SC-2 | Same-tenant connectivity | tenant-isolation-acceptance/2 (tasks.md 6.2) | alpha-c1 pings alpha-c2's tailnet IPv4 successfully (tailscale ping --until-direct=false) | Ping to an unassigned address inside alpha's /22 fails |
| SC-3 | Bravo is populated | tenant-isolation-acceptance/2 (tasks.md 6.2) | bravo's GET /api/v1/node lists exactly two online nodes (bravo-c1, bravo-c2) | The same query against bravo before its clients join lists zero nodes |
| SC-4 | No cross-tenant netmap entries | tenant-isolation-acceptance/2 (tasks.md 6.2) | tailscale status --json on alpha-c1/alpha-c2 contains no bravo node public keys | Assertion is shown to fire when fed a status fixture that includes bravo-c1's key |
| SC-5 | No cross-tenant reachability | tenant-isolation-acceptance/2 (tasks.md 6.2) | alpha-c1 ping/curl to bravo-c1's tailnet IPv4 (disjoint /22) fails within 10s | In the same run, bravo-c2 pings bravo-c1 successfully, proving the target is alive and reachable from its own tenant |
| SC-6 | Credentials are tenant-bound | tenant-isolation-acceptance/2 (tasks.md 6.2) | tailscale up --login-server https://bravo.know-me.tools with alpha's pre-auth key is rejected; alpha's admin key gets 401 from bravo /api/v1 | bravo's own pre-auth key and admin key succeed against bravo |
| SC-7 | Shared derper relays only verified nodes | shared-derp-verify-fanout/2 (tasks.md 5.2) | With TS_DEBUG_ALWAYS_USE_DERP=1, `tailscale ping alpha-c2` from alpha-c1 and `tailscale ping bravo-c2` from bravo-c1 succeed via DERP(know-me) region; the derper's log shows a verify call per connecting node; every tenant's rendered DERP map contains only the derp.know-me.tools region and no derp.urls; from a client pod, derp.know-me.tools resolves to the derper Service IP (not the Gateway) and GET /derp/probe answers from the derper | With the operator's /verify made unreachable (NetworkPolicy deny from derper), a newly started client alpha-c3 is refused by the derper (log: not admitted) and its DERP-only ping to alpha-c1 fails; a node key registered in no tenant is refused even with /verify reachable |
| SC-8 | Concurrent creates get disjoint prefixes | add-tenant-operator-foundation/3 (tasks.md 1.3) | Applying 5 Tenants in one kubectl apply yields 5 Ready tenants with pairwise-disjoint ipv4Prefix/ipv6Prefix | Fed a fixture containing two Tenants with the same ipv4Prefix, the SC-8 pairwise-disjoint assertion fails; separately, the allocator test with injected resourceVersion conflicts and retries enabled still returns disjoint prefixes |
| SC-9 | State survives restart | provision-tenant-headscale-instance/2 (tasks.md 3.2) | After deleting alpha's headscale pod, alpha-c1/alpha-c2 return to online with the same node IDs and IPs, with no re-auth | Restart without the PVC (fixture) forces re-registration, proving the check detects lost noise state |
| SC-10 | Per-tenant metrics | provision-tenant-headscale-instance/5 (tasks.md 3.5) | Scraping each tenant metrics Service returns headscale_ metrics, and the Service carries label tenant=<name> | A non-tenant Service is not selected by the monitoring selector |
| SC-11 | Tenant credential confinement | tenant-isolation-acceptance/2 (tasks.md 6.2) | Namespace tenant-alpha contains only alpha's Secrets; alpha's DB role cannot connect to hs_bravo | The admin role can connect to hs_bravo, proving the denial is role-specific |

Budgets: 900 min wall time, 2500 tool calls, 3 repair attempts per failing scenario, no-progress limit 3, tokens UNKNOWN (fallback: tool-call ceiling). Exhaustion → checkpoint + BLOCKED, never a silent pass.
Freshness keys: contract digest, plan revision, change spec digests, git tree hash of controlplane/ and deploy/ (operator image digest), headscale, tailscale-client and derper image digests, Envoy Gateway, cert-manager and k3d versions. A change to any key invalidates only the evidence that depends on it. The full boundary packet re-runs after task 6.5 remediation and after any later implementation or image change.

Boundary execution packet (single run, post-implementation only):
- `go build ./... && go test ./...`
- `cd controlplane && go build ./... && go vet ./... && go test ./...`
- `for d in deploy/base deploy/overlays/*/; do kustomize build "$d" >/dev/null || exit 1; done`
- `bash controlplane/hack/e2e/run.sh --cluster mtcp-e2e --evidence .kbd-orchestrator/phases/multi-tenant-control-plane/evidence/e2e.json`

COMMANDS TO RUN
/opsx:new add-tenant-operator-foundation
/opsx:new provision-tenant-database
/opsx:new provision-tenant-headscale-instance
/opsx:new route-tenant-hostnames
/opsx:new shared-derp-verify-fanout
/opsx:new tenant-isolation-acceptance
/opsx:new multi-tenancy-operator-docs

PLAN COMPLETE
