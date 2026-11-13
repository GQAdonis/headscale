# Design: tenant-isolation-acceptance

## Context

See proposal.md and the plan's contract binding table (SC-1..SC-11 with oracles and negative controls). Verification is agent-run with recorded operator authorization; no operator hands are needed (prod DNS-01 is NOT_EXERCISED). Tenant tailnet IPs are disjoint (decision 8a), so IP reachability checks are meaningful; netmap checks still use node keys.

## Goals / Non-Goals

**Goals:** one reproducible run that proves or disproves every scenario with a negative control that shows the check can fail; an independent security gate.

**Non-Goals:** load or scale testing, upgrade/backup/delete scenarios, production DNS-01, multi-cluster.

## Decisions

1. **k3d with real components** (cert-manager, Envoy Gateway, dev Postgres, deployed derper, official headscale and tailscale images pinned by digest). Rejected: mocks for the e2e layer (would not exercise `/ts2021` or DERP).
2. **Topology:** two clients per tenant so same-tenant connectivity (SC-2) and the SC-5 liveness control (bravo-c2 → bravo-c1) are real; Bravo populated before any isolation check (SC-3); alpha-c3 started only for the SC-7 fail-closed control.
3. **DERP-only clients** (`TS_DEBUG_ALWAYS_USE_DERP=1`) force relay through the shared derper so SC-7 exercises verification.
4. **DNS:** CoreDNS rewrites `*.know-me.tools` to the Gateway Service and `derp.know-me.tools` to the derper Service (explicit entry wins). SC-7 asserts the resolution and a `/derp/probe` answer.
5. **Negative controls are first-class:** each scenario records the oracle result and the control result; a scenario passes only when the oracle passes and the control behaves as specified. Fixture-based controls (SC-4, SC-8, SC-9) run the same assertion code against a fixture.
6. **Evidence:** one JSON document with, per scenario, status, timestamps, commands, outputs needed to judge it, and the freshness keys (contract digest, plan revision, spec digests, `controlplane/` and `deploy/` tree hash, operator, headscale, tailscale and derper image digests, Envoy Gateway, cert-manager and k3d versions). A changed key invalidates dependent evidence.
7. **Security gate:** threat model (6.3) may start in round 4; the review (6.4) starts only after the complete implementation. One batched remediation (6.5) and one re-review (6.6) cycle; anything still blocking after that is escalated, not waived.
8. **Budgets** from plan.md: 3 repair attempts per failing scenario, no-progress limit 3; exhaustion is a checkpoint and BLOCKED, never a silent pass.

## Task ownership and acceptance

| Task | Role | Accepted when (spec requirement) |
|---|---|---|
| 6.1 | controlplane-engineer | Harness topology and bring-up |
| 6.2 | controlplane-engineer | SC-1 … SC-11 requirements; Evidence record |
| 6.3 | security-reviewer | Threat model |
| 6.4 | security-reviewer | Security review closure (findings recorded) |
| 6.5 | controlplane-engineer | Security review closure (fix evidence per finding) |
| 6.6 | security-reviewer | Security review closure (zero open blocking) |

No core-engineer task. If remediation requires a headscale core change, it becomes a separate spec amendment assigned to core-engineer, limited to an upstream-friendly hook with tests.

## Risks / Trade-offs

- [Flaky e2e from timing] → Retries with deterministic waits on observable state, bounded by the repair budget.
- [Controls that cannot fail make scenarios vacuous] → Every scenario has a control whose expected outcome is the opposite of the oracle's or a fixture that must trip the assertion.
- [Review in the builder's context is not independent] → 6.3/6.4/6.6 run as the read-only security-reviewer in a separate context.
- [Local machine resources for k3d] → Documented prerequisites; teardown is idempotent.

## Migration Plan

Not applicable (test and review artifacts only).
