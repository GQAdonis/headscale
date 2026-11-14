# Spec Delta: tenant-model

## ADDED Requirements

### Requirement: Suspend field
The Tenant SHALL accept an optional boolean `spec.suspend` that defaults to `false`, and its status SHALL expose a `Suspended` condition, with `Ready` reason `Suspended` while the Tenant is suspended.

#### Scenario: Default is not suspended
- **WHEN** a Tenant is applied without `spec.suspend`
- **THEN** the stored object has `spec.suspend: false`

#### Scenario: Suspend accepted
- **WHEN** `kubectl patch tenant alpha --type merge -p '{"spec":{"suspend":true}}'` is run
- **THEN** admission accepts it and the stored Tenant has `spec.suspend: true`

### Requirement: Per-tenant image field
The Tenant SHALL accept an optional `spec.headscaleImage`, and admission MUST reject any value not of the form `<repo>[:tag]@sha256:<64 lowercase hex>`. Status SHALL expose the observed image as `status.headscaleImage`.

#### Scenario: Digest-pinned image accepted
- **WHEN** `spec.headscaleImage` is set to `registry.local/headscale:v1@sha256:` followed by 64 hex characters
- **THEN** admission accepts it

#### Scenario: Tag-only image rejected (LC-5 negative control)
- **WHEN** `spec.headscaleImage` is set to `headscale:tag-without-digest`
- **THEN** admission rejects the request and the stored Tenant is unchanged

#### Scenario: Malformed digest rejected
- **WHEN** `spec.headscaleImage` ends in `@sha256:` followed by fewer than 64 hex characters or by uppercase hex
- **THEN** admission rejects the request

### Requirement: Lifecycle flags
The operator SHALL accept `--deletion-grace-period` (default `168h`, MUST be greater than 0) and `--prefix-quarantine` (default `720h`, MUST be 0 or greater, where 0 disables quarantine). It MUST refuse to start on an invalid value and name the flag.

#### Scenario: Defaults
- **WHEN** the operator starts without either flag
- **THEN** the deletion grace period is `168h` and the prefix quarantine is `720h`

#### Scenario: Zero grace period refused
- **WHEN** the operator is started with `--deletion-grace-period=0s` or a negative value
- **THEN** it exits with an error naming `--deletion-grace-period`

#### Scenario: Negative quarantine refused
- **WHEN** the operator is started with `--prefix-quarantine=-1h`
- **THEN** it exits with an error naming `--prefix-quarantine`

#### Scenario: Zero quarantine accepted
- **WHEN** the operator is started with `--prefix-quarantine=0s`
- **THEN** it starts normally, and released prefixes become reusable immediately
