# Spec Delta: tenant-routing

## ADDED Requirements

### Requirement: Late Gateway API discovery
The operator SHALL detect Gateway API resources installed after it started, and the route stage SHALL converge once they exist, without an operator restart. Until they exist, the route stage MUST report `RouteReady=False` with reason `GatewayAPIUnavailable`.

#### Scenario: CRDs installed after start (DB-2 oracle)
- **WHEN** the manager starts without the Gateway API CRDs, a Tenant is created, and the CRDs are installed afterwards
- **THEN** the Tenant's route stage converges to `RouteReady=True` without the manager restarting

#### Scenario: Discovery disabled (DB-2 negative control)
- **WHEN** the same sequence runs with re-discovery disabled by the test hook
- **THEN** the route stage stays at `RouteReady=False` with reason `GatewayAPIUnavailable`

### Requirement: Server-defaulted route fields are not drift
The route stage MUST compare only the fields the operator sets, and SHALL treat values that the API server fills in by default as matching. A route that differs from the desired route only in server-defaulted fields MUST NOT be updated.

#### Scenario: Defaulted route left alone
- **WHEN** a Tenant's HTTPRoute holds server-defaulted values in compared fields (for example backendRef `group`, `kind` or `weight`) and the Tenant is reconciled repeatedly
- **THEN** no update is issued to the HTTPRoute and its `resourceVersion` does not change

#### Scenario: Real drift corrected
- **WHEN** the HTTPRoute's hostname is edited out of band
- **THEN** the next reconcile restores hostname `<name>.know-me.tools`
