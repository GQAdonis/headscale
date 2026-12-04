# Spec Delta: shared-derp

## MODIFIED Requirements

### Requirement: Bounded and observable fan-out
The fan-out MUST bound concurrent tenant calls, apply a per-tenant timeout and an overall deadline shorter than the derper's verify timeout, and SHALL expose metrics for decisions and fail-closed denials. The per-tenant call metric SHALL count every tenant call dispatched, including calls cancelled because a decision was reached early.

#### Scenario: Slow tenant
- **WHEN** one tenant never answers and no tenant admits
- **THEN** the operator answers deny before the overall deadline

#### Scenario: Early admit still counts every call
- **WHEN** three tenants are called for one request and the first answer is an admit, so the other two calls are cancelled
- **THEN** the tenant-call metric increases by three for that request
