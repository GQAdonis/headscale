# Spec Delta: tenant-instance

## ADDED Requirements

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
