# Spec Delta: operator-docs

## Purpose

Gives cluster operators accurate documentation for installing, using and troubleshooting the multi-tenant control plane, including what it deliberately does not support yet.

## ADDED Requirements

### Requirement: Documentation set
`docs/multi-tenancy/` SHALL contain `index.md`, `install.md`, `tenants.md`, `derp.md`, `metrics.md`, `limitations.md` and `troubleshooting.md`.

#### Scenario: Pages present
- **WHEN** the docs directory is listed
- **THEN** all seven pages exist and `index.md` links to the other six

### Requirement: Commands match delivered behavior
Every command and resource field in the documentation SHALL come from the e2e harness transcript or the implementation, and MUST be cross-checked against them before the change closes.

#### Scenario: Documented command drift
- **WHEN** a documented command or field differs from the transcript or implementation
- **THEN** the documentation is corrected before the change is complete

### Requirement: Install prerequisites
`install.md` SHALL list the prerequisites: Gateway API with Envoy Gateway, cert-manager, a DNS-01 provider and its credentials Secret, wildcard DNS for `*.know-me.tools` to the Gateway, a separate `derp.know-me.tools` record to the derper LoadBalancer, LoadBalancer support for 443/tcp and 3478/udp, and the Postgres admin Secret.

#### Scenario: DERP DNS record documented
- **WHEN** an operator follows `install.md`
- **THEN** it instructs them to point `derp.know-me.tools` at the derper LoadBalancer and not at the Gateway

### Requirement: Limitations stated
`limitations.md` SHALL state that tenant upgrade, backup/restore, suspend and delete are unsupported, that deleting a Tenant is held by a finalizer and reports `DeletionNotSupported`, that production DNS-01 issuance was not exercised, and that the operator holds `pods/exec` in every tenant namespace through a per-namespace RoleBinding (accepted risk A1 after the B1 narrowing; no cluster-wide exec).

#### Scenario: Operator tries to delete a Tenant
- **WHEN** an operator reads the limitations page
- **THEN** it explains the stuck-in-deletion behavior and the `DeletionNotSupported` reason

### Requirement: Tenant, DERP and metrics usage
The docs SHALL explain creating a Tenant and reading its status and pre-auth key Secret, the shared derper and its fail-closed verification, and scraping per-tenant metrics by the `tenant` label.

#### Scenario: Create a tenant from the docs
- **WHEN** an operator follows `tenants.md` on a cluster installed per `install.md`
- **THEN** the Tenant becomes Ready and a client can join with the documented pre-auth key retrieval steps

### Requirement: Troubleshooting
`troubleshooting.md` SHALL map each Tenant condition reason the operator can report to its likely cause and remedy.

#### Scenario: Condition reason lookup
- **WHEN** a Tenant shows a not-Ready condition reason
- **THEN** the troubleshooting page has an entry for that reason
