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
