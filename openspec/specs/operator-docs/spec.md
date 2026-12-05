# operator-docs Specification

## Purpose
Gives cluster operators accurate documentation for installing, using and troubleshooting the multi-tenant control plane, including what it deliberately does not support yet.

## Requirements

### Requirement: Documentation set
`docs/multi-tenancy/` SHALL contain `index.md`, `install.md`, `tenants.md`, `derp.md`, `metrics.md`, `limitations.md` and `troubleshooting.md`.

#### Scenario: Pages present
- **WHEN** the docs directory is listed
- **THEN** all seven pages exist and `index.md` links to the other six

### Requirement: Commands match delivered behavior
Every command and resource field in the documentation SHALL come from the e2e harness transcript or the implementation, and MUST be cross-checked against them before the change closes. Every verification-status statement SHALL cite the boundary run ID and scenario verdicts, and no `PENDING-BOUNDARY` marker MAY remain when the change closes.

#### Scenario: Documented command drift
- **WHEN** a documented command or field differs from the transcript or implementation
- **THEN** the documentation is corrected before the change is complete

#### Scenario: Pending markers replaced
- **WHEN** `docs/multi-tenancy/` is searched for `PENDING-BOUNDARY` at change close
- **THEN** there are no matches, and each verification statement names the boundary evidence run ID

### Requirement: Install prerequisites
`install.md` SHALL list the prerequisites: Gateway API with Envoy Gateway, cert-manager, a DNS-01 provider and its credentials Secret, wildcard DNS for `*.know-me.tools` to the Gateway, a separate `derp.know-me.tools` record to the derper LoadBalancer, LoadBalancer support for 443/tcp and 3478/udp, and the Postgres admin Secret. It SHALL also document the operator flags `--deletion-grace-period` and `--prefix-quarantine` with their defaults, the controlplane CI workflow, and that the operator image is built only by its Dockerfile.

#### Scenario: DERP DNS record documented
- **WHEN** an operator follows `install.md`
- **THEN** it instructs them to point `derp.know-me.tools` at the derper LoadBalancer and not at the Gateway

#### Scenario: Lifecycle flags documented
- **WHEN** an operator reads `install.md`
- **THEN** it states `--deletion-grace-period` (default `168h`, must be greater than 0) and `--prefix-quarantine` (default `720h`, 0 disables quarantine), names `.github/workflows/controlplane.yml`, and states that there is no nix package or vendor hash for the operator

### Requirement: Limitations stated
`limitations.md` SHALL state the lifecycle behavior and its limits: delete keeps data for the grace period and then purges it irreversibly; released prefixes are quarantined, which shrinks the pool; upgrade is roll-forward only; backup/restore is unsupported; a deleted or suspended tenant's established relay sessions persist until reconnect (A4); production DNS-01 issuance was not exercised; and the operator holds `pods/exec` in every tenant namespace through a per-namespace RoleBinding (accepted risk A1).

#### Scenario: Operator tries to delete a Tenant
- **WHEN** an operator reads the limitations page
- **THEN** it explains that a deleted Tenant is quiesced at once, kept for `--deletion-grace-period` with reason `GracePeriod`, then purged irreversibly, and that `DeletionNotSupported` is no longer reported

#### Scenario: Pool arithmetic stated
- **WHEN** an operator reads the limitations page
- **THEN** it states that the usable pool shrinks by the number of tenants deleted within the last `--prefix-quarantine` window, given about 4000 `/22` slots

#### Scenario: Upgrade rollback stated as unsupported
- **WHEN** an operator reads the limitations page
- **THEN** it states that rolling a tenant back to an older image after headscale migrations is unsupported because migrations are forward-only

### Requirement: Tenant, DERP and metrics usage
The docs SHALL explain creating a Tenant and reading its status and pre-auth key Secret; deleting, suspending, resuming and upgrading a Tenant; the shared derper and its fail-closed verification, including deny for deleting and suspended tenants; and scraping per-tenant metrics by the `tenant` label.

#### Scenario: Create a tenant from the docs
- **WHEN** an operator follows `tenants.md` on a cluster installed per `install.md`
- **THEN** the Tenant becomes Ready and a client can join with the documented pre-auth key retrieval steps

#### Scenario: Lifecycle runbooks
- **WHEN** an operator follows `tenants.md` to delete, suspend, resume or upgrade a Tenant
- **THEN** each runbook gives the `kubectl` command, the conditions and status fields to watch, and the expected outcome. The delete runbook also describes emergency finalizer removal and its consequences (resources and prefixes are not released)

### Requirement: Troubleshooting
`troubleshooting.md` SHALL map each Tenant condition reason the operator can report to its likely cause and remedy.

#### Scenario: Condition reason lookup
- **WHEN** a Tenant shows a not-Ready condition reason
- **THEN** the troubleshooting page has an entry for that reason
