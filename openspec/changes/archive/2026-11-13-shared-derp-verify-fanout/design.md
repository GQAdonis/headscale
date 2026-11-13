# Design: shared-derp-verify-fanout

## Context

See proposal.md. Each headscale instance answers `POST /verify` with `{"Allow": true}` only when the node key is registered in that instance (`hscontrol/handlers.go`, body capped at 4 KiB). The derper calls its verify URL for each connecting client and, with `-verify-client-url-fail-open=false`, refuses the client when the call fails. Relaying is by node key, so the derper does not route between tailnets; verification only decides who may use the relay.

## Goals / Non-Goals

**Goals:** only nodes registered in some tenant can use the relay; failures deny; every tenant's DERP map points only at this relay.

**Non-Goals:** per-tenant derpers, multiple regions, embedded DERP, a STUN-only deployment, rate limiting beyond bounded concurrency.

## Decisions

1. **Deployed derper + operator fan-out (7a).** Rejected: an unverified shared relay (open relay); a derper per tenant (cost, many LoadBalancers); headscale embedded DERP (ties the relay to one tenant's `server_url` and TLS).
2. **Decision table** (unit-tested, one test per row):

   | Tenant responses | Result |
   |---|---|
   | at least one admit (others any) | admit; cancel outstanding calls |
   | no admit, at least one timeout or error | deny; increment fail-closed metric |
   | all explicit deny | deny |
   | no Ready tenants | deny |

   Unknown node keys are denied even when every tenant answers.
3. **Bounded fan-out.** A worker limit caps concurrent calls; each tenant call has its own timeout, and the whole decision has a deadline below the derper's own verify timeout. Requests over 4 KiB or malformed are rejected (deny).
4. **Admit-only cache** keyed by node public key with a short TTL (seconds). Denies are never cached, so a newly registered node is admitted on its next attempt. A key removed from a tenant may reconnect from the cache until the TTL expires (default 10 s, at most 60 s). The TTL is not the whole revocation bound (security review 6.4, M1): the derper verifies a client only when it connects, so a removed node keeps an established DERP session until it disconnects; and headscale's `/verify` admits every registered node, expired ones included (`hscontrol/handlers.go`, `VerifyHandler`), so only deleting a node revokes relay access, at its next connect. Re-verification of every session is forced with `kubectl -n controlplane-derp rollout restart deployment/derper`. Accepted and documented (risk A4).
5. **Endpoint confinement.** `/verify` listens on an operator port not exposed through the Gateway; NetworkPolicy admits only the derper pods to it. The operator reaches tenants on :8080 through an explicit allow.
6. **DNS.** Production needs a separate `derp.know-me.tools` record to the derper LoadBalancer (documented in change 7). The e2e harness maps it in CoreDNS to the derper Service, never to the Gateway (plan round-2 CRITICAL).
7. **DERP map.** Rendered as a file under `derp.paths`: one region (`know-me`) with one node `derp.know-me.tools`; `derp.urls: []`; `derp.server.enabled: false`.

## Task ownership and acceptance

| Task | Role | Accepted when (spec requirement) |
|---|---|---|
| 5.1 | controlplane-engineer | Verify endpoint; Fan-out decision; Bounded and observable fan-out; Admit-only caching |
| 5.2 | controlplane-engineer | Shared derper deployment; Verify endpoint confinement; Relay hostname resolution; SC-7 |
| 5.3 | controlplane-engineer | Tenant DERP map |

No core-engineer task: headscale `/verify` is used as is.

## Risks / Trade-offs

- [Fan-out latency grows with tenant count] → Bounded concurrency, early return on first admit, admit cache.
- [A flood of unknown keys exhausts the operator] (security review 6.4, H2) → derper accept rate limit (100/s, burst 200); in the operator a global cap of 64 fan-outs in flight (beyond it: immediate deny, reason `overloaded`), a per-client-address rate limit (2/s, burst 10; reason `rate_limited`), targets shuffled per decision, two replicas with a PodDisruptionBudget. Denies are still never cached (decision 4).
- [A slow or broken tenant denies nobody else's admitted nodes but can delay decisions] → Per-tenant timeout; an admit from another tenant wins.
- [Operator outage stops new relay admissions] → Intended fail-closed behavior; existing relay sessions continue; SC-7 negative control proves it.
- [Derper image provenance] → Pinned build by digest; `Dockerfile.derper` is marked testing-only upstream, so the image source is recorded in deploy and reviewed in 6.4.

## Migration Plan

Greenfield. Rollback: remove the derper; tenant clients fall back to direct connections only (no public DERP map is configured).
