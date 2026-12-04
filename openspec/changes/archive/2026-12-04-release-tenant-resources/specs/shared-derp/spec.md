# Spec Delta: shared-derp

## MODIFIED Requirements

### Requirement: Fan-out decision
For each request the operator SHALL ask every Ready tenant that is neither deleting (non-zero `metadata.deletionTimestamp`) nor suspended (`spec.suspend: true`) and decide: admit if any of them admits; otherwise deny if any call timed out or failed; deny if all deny; deny if no such tenant exists. Eligibility MUST be read from those fields, not from status conditions.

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

#### Scenario: Deleting tenant's key denied
- **WHEN** gamma-c1's registered node key was admitted before `kubectl delete tenant gamma`, and the same key is presented after the delete
- **THEN** the derper refuses it, the operator logs `decision=deny reason=tenant_deleting` for that key, and `controlplane_verify_decisions_total{decision="deny",reason="tenant_deleting"}` increases by at least 1
- **AND** in the same window bravo-c1's registered key is admitted

#### Scenario: Suspended tenant's key denied
- **WHEN** alpha-c1's registered node key was admitted and Tenant `alpha` is then patched to `spec.suspend: true`
- **THEN** the same key is refused with `decision=deny reason=tenant_suspended` and that counter increases, while bravo-c1's key is still admitted

#### Scenario: Cached admit not honored after delete
- **WHEN** a key was admitted by tenant `gamma` within the admit-cache TTL and `gamma` then gets a deletion timestamp
- **THEN** the next verify for that key is denied without waiting for the cache entry to expire
