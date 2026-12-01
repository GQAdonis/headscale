# Final cross-model review triage (lead, 2026-11-12)

Judge: moonshot/k3.1-pro-highspeed via liter-llm; 8 slices of the branch diff main...HEAD (tests/generated excluded); all sycophancy screens PASS.

| # | Slice | Finding | Verdict | Action |
|---|---|---|---|---|
| 1 | controller-a | expired pre-auth key re-minted vs spec "Idempotent reconcile" | Spec/decision conflict | Amend tenant-instance spec to the operator decision of 2026-11-11 (consumed kept, expired-unused re-minted) |
| 2 | controller-b | RouteReady from stale generation / other controller's parent status | VALID | Require ObservedGeneration == Generation and ControllerName match |
| 3 | verify | buffered admit lost when ctx.Done wins the select | VALID | Drain buffered results before timing out |
| 4 | verify | parseResponse accepts trailing JSON | VALID | Require EOF after the single value |
| 5 | pgprovision | unstamped-DB recovery vs M4 | FALSE POSITIVE | NM1 (rereview 6.6) intentionally added recovery only for a DB owned by the role stamped with this UID |
| 6 | pgprovision | capacity check not serialized across replicas | VALID | Advisory transaction lock around count + CREATE ROLE |
| 7 | api-exec | missing DeepCopyObject | FALSE POSITIVE | zz_generated excluded from slice; build/vet/test pass |
| 8 | deploy-base | operator can remove tenant label to dodge tenant-service-type, then restore | VALID | VAP: on UPDATE the operator may not change or remove an already-set tenant label or UID |
| 9 | deploy-components | use `__namespace__` | FALSE POSITIVE | envtest proved `__namespace__` never resolves (fail-open); `namespace` is correct (32b18637) |

# Spec Delta: tenant-instance

## Purpose

Runs and bootstraps one headscale instance per tenant so that the tenant has its own control server, admin credential and pre-auth key, with state that persists and metrics attributable to the tenant.

## ADDED Requirements

### Requirement: Rendered tenant configuration
For Tenant `<t>` the system SHALL render a headscale configuration with `server_url` `https://<t>.know-me.tools`, `dns.base_domain` `<t>.ts.know-me.tools`, the Tenant's allocated IPv4 and IPv6 prefixes, Postgres settings from `headscale-db`, metrics on port 9090, and the embedded DERP server disabled.

#### Scenario: Config for alpha
- **WHEN** Tenant `alpha` with ipv4Prefix `100.64.4.0/22` is reconciled
- **THEN** the rendered config has `server_url: https://alpha.know-me.tools`, `dns.base_domain: alpha.ts.know-me.tools`, `prefixes.v4: 100.64.4.0/22`, and metrics listening on `:9090`

#### Scenario: Unsafe server URL refused
- **WHEN** rendering would produce a `server_url` host equal to or under `dns.base_domain`
- **THEN** the renderer returns an error and the Tenant is not Ready

#### Scenario: No credentials in the ConfigMap
- **WHEN** the rendered ConfigMap is inspected
- **THEN** it contains no database password or API key; database credentials reach the pod only through environment variables sourced from the Secret

### Requirement: Tenant workload
The system SHALL run each tenant instance in `tenant-<name>` as a single-replica Deployment with Recreate strategy, a non-root security context, an image pinned by digest, and a PersistentVolumeClaim holding the noise private key.

#### Scenario: Workload objects
- **WHEN** Tenant `alpha` is reconciled
- **THEN** `tenant-alpha` contains the ConfigMap, PVC, a 1-replica Recreate Deployment running as non-root with an `@sha256:` image reference, and a Service

### Requirement: Instance state survives restart
Deleting a tenant's headscale pod MUST NOT force joined nodes to re-authenticate or change their node IDs or addresses.

#### Scenario: Pod restart
- **WHEN** alpha's headscale pod is deleted and replaced
- **THEN** alpha-c1 and alpha-c2 return online with the same node IDs and IPs without re-auth

#### Scenario: Restart check detects lost state
- **WHEN** the restart check runs against a fixture where the instance restarted without its PVC
- **THEN** the check reports re-registration and fails

### Requirement: Admin API key bootstrap
The system SHALL obtain the tenant's first admin API key by executing `headscale apikeys create` inside the tenant's own pod, store it in Secret `headscale-admin` in `tenant-<name>`, verify it via `/api/v1` on each reconcile, and mint a replacement when the instance answers 401.

#### Scenario: First bootstrap
- **WHEN** a tenant instance becomes available and `headscale-admin` does not exist
- **THEN** the operator execs `headscale apikeys create` in that tenant's pod and writes the key to `headscale-admin`

#### Scenario: Revoked key re-minted
- **WHEN** the stored key gets 401 from the tenant's `/api/v1`
- **THEN** the operator mints a new key by exec and replaces the Secret value

#### Scenario: Health with admin key
- **WHEN** `GET https://alpha.know-me.tools/api/v1/health` is called with alpha's admin key
- **THEN** it returns 200

### Requirement: Tenant user and pre-auth key
Using the tenant's admin key and `/api/v1`, the system SHALL ensure a tenant user exists and SHALL create a single-use pre-auth key for it, stored in a Secret in `tenant-<name>` whose name is recorded in `status.preAuthKeySecret`.

#### Scenario: Pre-auth key issued
- **WHEN** the instance is bootstrapped
- **THEN** a pre-auth key Secret exists in `tenant-<name>`, `status.preAuthKeySecret` names it, and a tailscale client can join `https://<t>.know-me.tools` with that key

### Requirement: Idempotent reconcile
Reconciling an already-provisioned Tenant, including after an operator restart, MUST NOT create additional users, pre-auth keys, API keys or Secrets, except (operator decision 2026-11-11) that a pre-auth key which expired unused SHALL be replaced by one new key per expiry in the existing Secret. A used pre-auth key MUST be kept. Admin key replacement follows "Admin API key bootstrap".

#### Scenario: Operator restart
- **WHEN** the operator restarts and reconciles a Ready Tenant
- **THEN** the tenant's user, pre-auth key Secret and admin key are unchanged and no new key is created

#### Scenario: Expired unused pre-auth key replaced
- **WHEN** a Ready Tenant's stored pre-auth key expires without having been used and the Tenant is reconciled repeatedly
- **THEN** exactly one new single-use pre-auth key is created and written to the existing pre-auth key Secret, the user is not recreated, no other key or Secret is created, and later reconciles before the new key expires create no further key

#### Scenario: Consumed pre-auth key kept
- **WHEN** a Ready Tenant's stored pre-auth key has been used to register a node, including after that key's expiry time has passed
- **THEN** reconciling the Tenant keeps the stored key and creates no new pre-auth key

### Requirement: Secrets are never exposed
The system MUST NOT write API keys, pre-auth keys or database passwords to Tenant status, Kubernetes events or operator logs; status SHALL reference Secrets by name only.

#### Scenario: Status and logs inspected
- **WHEN** Tenant status, events and operator logs are searched for the admin key and pre-auth key values
- **THEN** neither value is found

### Requirement: Tenant readiness
A Tenant SHALL report `Ready=True` only when its database, instance, verified admin key and pre-auth key Secret are all in place, with status hostname `<t>.know-me.tools` and an ipv4Prefix inside `100.64.0.0/10`.

#### Scenario: Tenant create converges
- **WHEN** Tenant `alpha` is applied on a cluster with the operator installed
- **THEN** `kubectl get tenant alpha -o json` shows `Ready=True`, hostname `alpha.know-me.tools`, an ipv4Prefix inside `100.64.0.0/10`, and `preAuthKeySecret` set

#### Scenario: Reserved tenant never Ready
- **WHEN** a Tenant named `derp` is applied
- **THEN** admission rejects it and no instance is created

### Requirement: Tenant instance network exposure
Tenant instance pods SHALL accept ingress only from the Gateway data plane and the operator on the HTTP port, and from the monitoring namespace on the metrics port, and MUST NOT accept ingress from other tenant namespaces.

#### Scenario: Other tenant blocked
- **WHEN** a pod in `tenant-bravo` connects to alpha's headscale Service
- **THEN** the connection is refused or times out

### Requirement: Per-tenant metrics
Each tenant metrics Service SHALL expose headscale metrics and carry label `tenant=<name>`; the optional monitoring component SHALL select only Services carrying the `tenant` label.

#### Scenario: Scrape tenant metrics
- **WHEN** each tenant's metrics Service is scraped
- **THEN** the response contains `headscale_` metrics and the Service has label `tenant=<name>`

#### Scenario: Non-tenant Service not selected
- **WHEN** a Service without the `tenant` label exists in the cluster
- **THEN** the monitoring selector does not select it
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
# Spec Delta: tenant-routing

## Purpose

Routes each tenant hostname under `know-me.tools` over TLS to that tenant's headscale instance, including the Tailscale control-protocol upgrade, without ever reaching another tenant.

## ADDED Requirements

### Requirement: Per-tenant route
For each Tenant the system SHALL create exactly one route in `tenant-<name>` that matches hostname `<name>.know-me.tools` and forwards to that tenant's headscale Service.

#### Scenario: Route created
- **WHEN** Tenant `alpha` is reconciled
- **THEN** an HTTPRoute in `tenant-alpha` exists with hostname `alpha.know-me.tools` and a backend of alpha's Service, attached to the shared Gateway

### Requirement: Control protocol upgrade passes through
Requests to `/ts2021` carrying `Upgrade: tailscale-control-protocol` SHALL be upgraded end to end to the tenant instance, so a stock Tailscale client can register through the Gateway.

#### Scenario: Client registers through the Gateway
- **WHEN** a tailscale client runs `tailscale up --login-server https://alpha.know-me.tools` with alpha's pre-auth key
- **THEN** the client registers and appears as online in alpha's `/api/v1/node`

#### Scenario: Upgrade unsupported
- **WHEN** the routing layer cannot forward the `tailscale-control-protocol` upgrade
- **THEN** the change is reported BLOCKED to the operator and no alternative ingress controller is deployed without operator approval

### Requirement: Wildcard TLS for tenant hostnames
The Gateway SHALL terminate TLS for `*.know-me.tools` with a certificate issued by cert-manager; the dev overlay SHALL use a self-signed CA issuer.

#### Scenario: Dev TLS
- **WHEN** a client that trusts the dev CA connects to `https://alpha.know-me.tools`
- **THEN** the TLS handshake succeeds with a certificate valid for `alpha.know-me.tools`

### Requirement: Production issuer template
`deploy/` SHALL include a DNS-01 ClusterIssuer template for the wildcard certificate that references credentials by Secret name only and contains no provider credentials.

#### Scenario: Template renders without credentials
- **WHEN** the production gateway kustomization is built
- **THEN** it renders a DNS-01 ClusterIssuer and contains no Secret data

### Requirement: Host isolation
A request SHALL reach only the instance of the tenant named by its Host; a Host that matches no Tenant MUST NOT reach any tenant instance.

#### Scenario: Correct backend per host
- **WHEN** `GET /health` is sent to `alpha.know-me.tools` and to `bravo.know-me.tools`
- **THEN** each is answered by its own tenant instance

#### Scenario: Unknown host
- **WHEN** a request is sent with Host `nosuch.know-me.tools`
- **THEN** the Gateway returns 404 and no tenant backend receives it

### Requirement: Only tenant namespaces attach routes
The shared Gateway SHALL accept routes only from namespaces labelled as tenant namespaces by the operator, and no route SHALL claim a reserved hostname such as `derp.know-me.tools`.

#### Scenario: Route from a non-tenant namespace
- **WHEN** an HTTPRoute for `alpha.know-me.tools` is created in a namespace without the tenant label
- **THEN** the Gateway does not attach it and traffic to `alpha.know-me.tools` still reaches alpha's instance

#### Scenario: Reserved host not routed
- **WHEN** the Gateway's attached routes are listed
- **THEN** none has hostname `derp.know-me.tools`
