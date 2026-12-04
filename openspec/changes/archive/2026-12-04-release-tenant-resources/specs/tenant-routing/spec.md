# Spec Delta: tenant-routing

## MODIFIED Requirements

### Requirement: Per-tenant route
For each Tenant the system SHALL create exactly one route in `tenant-<name>` that matches hostname `<name>.know-me.tools` and forwards to that tenant's headscale Service. When the Tenant's deletion starts, the system SHALL delete that route and MUST NOT recreate it while the Tenant has a deletion timestamp.

#### Scenario: Route created
- **WHEN** Tenant `alpha` is reconciled
- **THEN** an HTTPRoute in `tenant-alpha` exists with hostname `alpha.know-me.tools` and a backend of alpha's Service, attached to the shared Gateway

#### Scenario: Route removed at deletion start
- **WHEN** `kubectl delete tenant gamma` is run
- **THEN** within 60 seconds the HTTPRoute in `tenant-gamma` is gone, `https://gamma.know-me.tools/health` no longer answers 200, and namespace `tenant-gamma` still exists during the grace period
