# Proposal: tenant-isolation-acceptance

## Why

Multi-tenancy is only worth shipping if isolation is proven against real clients, not inferred. The adopted contract requires a populated second tenant, key-based netmap checks, disjoint-prefix reachability checks, tenant-bound credentials, a verified shared relay, and a security review with no open blocking findings (G-04, G-07).

## What Changes

- `controlplane/hack/e2e/run.sh`: brings up k3d with cert-manager, Envoy Gateway and the dev overlay; trusts the dev CA in client pods; configures CoreDNS so tenant hostnames `*.know-me.tools` resolve to the Gateway and `derp.know-me.tools` resolves explicitly to the derper Service, never the Gateway; idempotent teardown.
- Creates tenants `alpha` and `bravo` and joins clients alpha-c1, alpha-c2, bravo-c1, bravo-c2 (plus alpha-c3 for the SC-7 control) with `TS_DEBUG_ALWAYS_USE_DERP=1`, so peer traffic relays through the shared derper.
- Runs SC-1..SC-11, each with its oracle and negative control, and writes JSON evidence to `.kbd-orchestrator/phases/multi-tenant-control-plane/evidence/e2e.json`.
- security-reviewer writes the tenant-isolation threat model (RBAC including cluster-wide `pods/exec`, Secrets, NetworkPolicy, derper verify, Postgres roles, API-key lifetime) and reviews the complete implementation; the builder remediates blocking findings; the security-reviewer re-reviews. The change closes only with zero open blocking findings.

## Capabilities

### New Capabilities

- `tenant-isolation-acceptance`: the executable acceptance contract for tenant isolation (harness topology, scenarios SC-1..SC-11 with negative controls, evidence, and the security review gate).

### Modified Capabilities

None.

## Impact

- New: `controlplane/hack/e2e/`, evidence JSON, `.agent-team/findings/security/` threat model and findings.
- Remediation (6.5) may touch code from any earlier change; the full boundary packet re-runs after remediation and after any later implementation or image change.
- Depends on: route-tenant-hostnames, shared-derp-verify-fanout. Enables: multi-tenancy-operator-docs.
- Unresolved plan review findings (round 2, not re-vetted) are exercised here: derp DNS mapping (SC-7), the `/verify` decision table (unit tests in 5.1, SC-7 controls), and evidence freshness keys.
