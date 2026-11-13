# Spec Delta: tenant-isolation-acceptance

## Purpose

Defines the executable acceptance contract that proves tenant isolation end to end: harness topology, scenarios SC-1 to SC-11 each with a negative control, evidence, and the security review gate.

## ADDED Requirements

### Requirement: Harness topology and bring-up
The harness SHALL create a k3d cluster with cert-manager, Envoy Gateway and the dev overlay, create tenants `alpha` and `bravo`, and join alpha-c1, alpha-c2, bravo-c1 and bravo-c2 with `TS_DEBUG_ALWAYS_USE_DERP=1`; CoreDNS SHALL map tenant hostnames to the Gateway and `derp.know-me.tools` to the derper Service.

#### Scenario: Bring-up and teardown
- **WHEN** `controlplane/hack/e2e/run.sh --cluster mtcp-e2e` runs twice in a row
- **THEN** both runs bring up the same topology and teardown leaves no cluster behind

### Requirement: SC-1 tenant create converges
Creating a Tenant SHALL converge to a Ready instance reachable at its hostname with an admin key and a pre-auth key, and a reserved name MUST never become a Tenant.

#### Scenario: Oracle
- **WHEN** `kubectl get tenant alpha -o json` is read after creation
- **THEN** it shows `Ready=True`, hostname `alpha.know-me.tools`, an ipv4Prefix inside `100.64.0.0/10` and `preAuthKeySecret` set, and `GET https://alpha.know-me.tools/api/v1/health` with alpha's admin key returns 200

#### Scenario: Negative control
- **WHEN** a Tenant named `derp` is applied
- **THEN** admission rejects it and it never becomes Ready

### Requirement: SC-2 same-tenant connectivity
Clients in the same tenant SHALL reach each other over tailnet IPv4.

#### Scenario: Oracle
- **WHEN** alpha-c1 runs `tailscale ping --until-direct=false` to alpha-c2's tailnet IPv4
- **THEN** the ping succeeds

#### Scenario: Negative control
- **WHEN** alpha-c1 pings an unassigned address inside alpha's `/22`
- **THEN** the ping fails

### Requirement: SC-3 second tenant is populated
The isolation checks SHALL run only against a populated second tenant.

#### Scenario: Oracle
- **WHEN** bravo's `GET /api/v1/node` is called after its clients join
- **THEN** it lists exactly two online nodes, bravo-c1 and bravo-c2

#### Scenario: Negative control
- **WHEN** the same query runs before bravo's clients join
- **THEN** it lists zero nodes

### Requirement: SC-4 no cross-tenant netmap entries
No client netmap SHALL contain a node key from another tenant.

#### Scenario: Oracle
- **WHEN** `tailscale status --json` is read on alpha-c1 and alpha-c2
- **THEN** neither contains any bravo node public key

#### Scenario: Negative control
- **WHEN** the same assertion is fed a status fixture that includes bravo-c1's key
- **THEN** the assertion fails

### Requirement: SC-5 no cross-tenant reachability
A client MUST NOT reach another tenant's node over its tailnet address.

#### Scenario: Oracle
- **WHEN** alpha-c1 pings or curls bravo-c1's tailnet IPv4 in bravo's disjoint `/22`
- **THEN** the attempt fails within 10 seconds

#### Scenario: Negative control
- **WHEN** in the same run bravo-c2 pings bravo-c1
- **THEN** the ping succeeds, proving the target is alive and reachable from its own tenant

### Requirement: SC-6 credentials are tenant-bound
A tenant's pre-auth key and admin key MUST be rejected by every other tenant's instance.

#### Scenario: Oracle
- **WHEN** a client runs `tailscale up --login-server https://bravo.know-me.tools` with alpha's pre-auth key, and alpha's admin key calls bravo's `/api/v1`
- **THEN** the registration is rejected and the API call returns 401

#### Scenario: Negative control
- **WHEN** bravo's own pre-auth key and admin key are used against bravo
- **THEN** both succeed

### Requirement: SC-7 shared derper relays only verified nodes
The shared derper SHALL relay for nodes registered in a tenant and MUST refuse clients when verification is unavailable or the node key is unknown.

#### Scenario: Oracle
- **WHEN** with `TS_DEBUG_ALWAYS_USE_DERP=1` alpha-c1 runs `tailscale ping alpha-c2` and bravo-c1 runs `tailscale ping bravo-c2`
- **THEN** both succeed via the `know-me` DERP region, the derper log shows a verify call per connecting node, every tenant's rendered DERP map contains only the `derp.know-me.tools` region and no `derp.urls`, and from a client pod `derp.know-me.tools` resolves to the derper Service IP (not the Gateway) and `GET /derp/probe` is answered by the derper

#### Scenario: Negative control
- **WHEN** a NetworkPolicy denies the derper's access to the operator's `/verify` and a new client alpha-c3 starts, and separately a node key registered in no tenant connects while `/verify` is reachable
- **THEN** the derper refuses alpha-c3 (log: not admitted) and its DERP-only ping to alpha-c1 fails, and the unregistered node key is also refused

### Requirement: SC-8 concurrent creates get disjoint prefixes
Concurrently created Tenants SHALL all converge with pairwise-disjoint prefixes.

#### Scenario: Oracle
- **WHEN** five Tenants are applied in one `kubectl apply`
- **THEN** all five become Ready with pairwise-disjoint ipv4Prefix and ipv6Prefix

#### Scenario: Negative control
- **WHEN** the pairwise-disjoint assertion is fed a fixture with two Tenants sharing an ipv4Prefix, and separately the allocator test injects resourceVersion conflicts with retries enabled
- **THEN** the assertion fails on the fixture, and the allocator still returns disjoint prefixes

### Requirement: SC-9 state survives restart
Restarting a tenant instance MUST NOT force its nodes to re-register.

#### Scenario: Oracle
- **WHEN** alpha's headscale pod is deleted
- **THEN** alpha-c1 and alpha-c2 return online with the same node IDs and IPs without re-auth

#### Scenario: Negative control
- **WHEN** the check runs against a fixture where the instance restarted without its PVC
- **THEN** the check detects forced re-registration and fails

### Requirement: SC-10 per-tenant metrics
Each tenant SHALL expose scrapeable metrics attributable to it.

#### Scenario: Oracle
- **WHEN** each tenant metrics Service is scraped
- **THEN** it returns `headscale_` metrics and the Service carries label `tenant=<name>`

#### Scenario: Negative control
- **WHEN** a Service without the `tenant` label exists
- **THEN** the monitoring selector does not select it

### Requirement: SC-11 tenant credential confinement
A tenant's credentials MUST stay in its namespace and its database role MUST NOT access another tenant's database.

#### Scenario: Oracle
- **WHEN** Secrets in `tenant-alpha` are listed and alpha's database role connects to `hs_bravo`
- **THEN** the namespace contains only alpha's Secrets and the connection is denied

#### Scenario: Negative control
- **WHEN** the admin role connects to `hs_bravo`
- **THEN** the connection succeeds, proving the denial is role-specific

### Requirement: Evidence record
The harness SHALL write one JSON evidence file recording, per scenario, the oracle result, the negative-control result and an overall status, plus the freshness keys; a scenario SHALL pass only when both its oracle and its control behave as specified.

#### Scenario: Control misbehaves
- **WHEN** a scenario's oracle passes but its negative control does not produce the expected result
- **THEN** the scenario is recorded as failed

### Requirement: Threat model
A tenant-isolation threat model SHALL exist covering RBAC including cluster-wide `pods/exec`, Secrets, NetworkPolicy, derper verification, Postgres roles and API-key lifetime, with each threat accepted or mitigated.

#### Scenario: Threat model coverage
- **WHEN** the threat model is reviewed
- **THEN** each listed area has at least one threat with a stated mitigation or explicit acceptance

### Requirement: Security review closure
The change SHALL close only when an independent security review of the complete implementation has recorded its findings with severity, every blocking finding has fix evidence, and the re-review leaves zero open blocking findings.

#### Scenario: Open blocking finding
- **WHEN** a blocking finding remains open after re-review
- **THEN** the change is not complete and documentation work does not start
