# tenant-instance Specification

## Purpose
Runs and bootstraps one headscale instance per tenant so that the tenant has its own control server, admin credential and pre-auth key, with state that persists and metrics attributable to the tenant.

## Requirements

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

### Requirement: Admin API key expiration is positive
The operator MUST refuse to start when `--api-key-expiration` is zero or negative, in any accepted unit, and SHALL name the flag in the error.

#### Scenario: Zero expiration refused
- **WHEN** the operator is started with `--api-key-expiration=0d`
- **THEN** it exits with an error naming `--api-key-expiration` and does not reconcile any Tenant

#### Scenario: Positive expiration accepted
- **WHEN** the operator is started with `--api-key-expiration=90d`
- **THEN** it starts normally

### Requirement: Admin key write failure recovery
If writing Secret `headscale-admin` fails after a new admin API key was minted, the system MUST NOT leave that key valid and untracked. It SHALL expire the key, or record its non-secret prefix and expire it on the next reconcile, and the key value MUST NOT be logged.

#### Scenario: Secret write fails after mint
- **WHEN** the operator mints an admin key and the `headscale-admin` Secret write fails
- **THEN** that key is expired in the tenant instance before or during the next reconcile, the next successful reconcile leaves exactly one valid operator-minted admin key, and no log or event contains the key value

#### Scenario: Stable status after replacement
- **WHEN** an admin key has been replaced successfully and the Tenant is reconciled again without changes
- **THEN** the `AdminKeyReady` condition message and status are unchanged by that reconcile

### Requirement: Suspend and resume
While `spec.suspend` is true and the Tenant has no deletion timestamp, the system SHALL run its instance with 0 replicas, report `Suspended=True` and `Ready=False` reason `Suspended`, and MUST NOT mint or rotate keys. Clearing it SHALL restore one replica with the same PVC and stored keys. A deleting Tenant MUST stay at 0 replicas whatever `spec.suspend` says.

#### Scenario: Suspend (LC-4 oracle, first half)
- **WHEN** `kubectl patch tenant alpha --type merge -p '{"spec":{"suspend":true}}'` is run
- **THEN** within 60 seconds alpha shows `Suspended=True`, `Ready=False` with reason `Suspended`, and its Deployment has 0 replicas, and the admin-key and pre-auth conditions are not set to a failure reason

#### Scenario: Resume keeps nodes and keys (LC-4 oracle, second half)
- **WHEN** alpha is then patched to `spec.suspend: false`
- **THEN** alpha-c1 and alpha-c2 return online with the same node IDs and IPs and no re-auth, the alpha pre-auth key ID annotation is unchanged, no new pre-auth or admin key is created, and alpha returns to `Ready=True`

#### Scenario: Other tenants unaffected (LC-4 negative control)
- **WHEN** alpha is suspended
- **THEN** bravo-c1 pings bravo-c2 successfully and bravo's headscale pod UID is unchanged

#### Scenario: Delete takes precedence
- **WHEN** a Tenant with a deletion timestamp in its grace period is patched to `spec.suspend: false`
- **THEN** its Deployment stays at 0 replicas and its `Deleting` condition is unchanged

### Requirement: Per-tenant headscale image
The system SHALL run a tenant's instance with `spec.headscaleImage` when set, otherwise with the operator's default image, and MUST change no other tenant's workload. It SHALL report `InstanceReady=False` reason `Upgrading` during the rollout, and set `status.headscaleImage` only once the new image is running.

#### Scenario: Per-tenant upgrade rolls forward (LC-5 oracle)
- **WHEN** `spec.headscaleImage` on bravo is set to the second build's digest
- **THEN** only tenant-bravo's Deployment image changes, `status.headscaleImage` reports that digest after the rollout completes, bravo-c1 and bravo-c2 return online with the same node IDs, and alpha's headscale pod UID and image are unchanged

#### Scenario: Status not reported before rollout completes
- **WHEN** bravo's new image has been set but its pod is not yet available
- **THEN** `InstanceReady` is `False` with reason `Upgrading` and `status.headscaleImage` still holds the previous image

#### Scenario: Default fallback
- **WHEN** `spec.headscaleImage` is cleared on bravo
- **THEN** bravo's Deployment returns to the operator's `--headscale-image`, and `status.headscaleImage` reports it after the rollout
