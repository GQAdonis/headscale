# Spec Delta: shared-derp

## Purpose

Provides one DERP relay shared by all tenants that admits only nodes registered in some tenant, failing closed, and makes it the only relay in every tenant's DERP map.

## ADDED Requirements

### Requirement: Verify endpoint
The operator SHALL serve `POST /verify` accepting the derper's admit-client request (node public key and source address) and answering with an admit-client response whose `Allow` field carries the decision.

#### Scenario: Malformed request
- **WHEN** `/verify` receives a body that is not a valid admit request or exceeds 4 KiB
- **THEN** it answers with `Allow: false` or an error status, and never admits

### Requirement: Fan-out decision
For each request the operator SHALL ask every Ready tenant's headscale `/verify` and decide: admit if any tenant admits; otherwise deny if any call timed out or failed; deny if all tenants deny; deny if no tenant is Ready.

#### Scenario: Admit plus timeout
- **WHEN** one tenant admits and another times out
- **THEN** the result is admit and outstanding calls are cancelled

#### Scenario: Deny plus timeout
- **WHEN** one tenant denies and another times out
- **THEN** the result is deny and the fail-closed metric increments

#### Scenario: All errors
- **WHEN** every tenant call errors
- **THEN** the result is deny

#### Scenario: All deny
- **WHEN** every tenant explicitly denies
- **THEN** the result is deny

#### Scenario: Unregistered node key
- **WHEN** a node key registered in no tenant connects to the derper while `/verify` is reachable
- **THEN** the derper refuses the client

### Requirement: Bounded and observable fan-out
The fan-out MUST bound concurrent tenant calls, apply a per-tenant timeout and an overall deadline shorter than the derper's verify timeout, and SHALL expose metrics for decisions and fail-closed denials.

#### Scenario: Slow tenant
- **WHEN** one tenant never answers and no tenant admits
- **THEN** the operator answers deny before the overall deadline

### Requirement: Admit-only caching
The operator SHALL cache only admit decisions, per node key, for a short bounded TTL, and MUST NOT cache deny decisions.

#### Scenario: Newly registered node
- **WHEN** a node is denied, then registers in a tenant, then reconnects
- **THEN** it is admitted on the reconnect without waiting for any cache expiry

### Requirement: Verify endpoint confinement
The `/verify` endpoint MUST be reachable only from derper pods and MUST NOT be routed through the tenant Gateway.

#### Scenario: Tenant pod calls verify
- **WHEN** a pod in a tenant namespace calls the operator's `/verify` port
- **THEN** the connection is refused or times out

### Requirement: Shared derper deployment
`deploy/` SHALL run a derper serving `derp.know-me.tools` with its own certificate, exposed by a LoadBalancer on 443/tcp and 3478/udp, with client verification enabled against the operator's `/verify` and `-verify-client-url-fail-open=false`.

#### Scenario: Verify unreachable fails closed
- **WHEN** a NetworkPolicy denies the derper's access to the operator's `/verify` and a new client alpha-c3 connects with `TS_DEBUG_ALWAYS_USE_DERP=1`
- **THEN** the derper refuses alpha-c3 (log shows it was not admitted) and its DERP-only ping to alpha-c1 fails

#### Scenario: Verified nodes relay
- **WHEN** clients run with `TS_DEBUG_ALWAYS_USE_DERP=1` and alpha-c1 pings alpha-c2 and bravo-c1 pings bravo-c2
- **THEN** both pings succeed via the `know-me` DERP region and the derper log shows a verify call for each connecting node

### Requirement: Relay hostname resolution
`derp.know-me.tools` SHALL resolve to the derper, and MUST NOT resolve to the tenant Gateway.

#### Scenario: Resolution from a client pod
- **WHEN** a client pod resolves `derp.know-me.tools` and requests `/derp/probe`
- **THEN** the address is the derper Service IP, not the Gateway's, and the probe is answered by the derper

### Requirement: Tenant DERP map
Every tenant configuration SHALL use a DERP map from `derp.paths` containing only the `derp.know-me.tools` region, with `derp.urls` empty and the embedded DERP server disabled.

#### Scenario: Rendered DERP map
- **WHEN** any tenant's rendered configuration is inspected
- **THEN** its DERP map has exactly one region whose node hostname is `derp.know-me.tools`, and `derp.urls` is empty
