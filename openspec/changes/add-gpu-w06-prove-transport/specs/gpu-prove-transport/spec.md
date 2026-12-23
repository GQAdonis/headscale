## ADDED Requirements

### Requirement: Prove private streaming, cancellation and peer removal on isolated tenants

The W06 owner SHALL satisfy the following contract. Run a synthetic model stub through the real isolated Headscale deployment and bridge. Use controlled peers before renting compute.

#### Scenario: B01 R04

- **GIVEN** an empty isolated tenant
- **WHEN** a worker joins with a one-use ephemeral key
- **THEN** the intended bridge reaches a private stub, the spent key fails on another controlled test identity and teardown removes the worker.
- **AND** Enrollment inventory, expected identity, connection transcript and final peer absence. Never preserve the secret itself.

#### Scenario: B02 R04

- **GIVEN** controlled direct and relay-only fixtures
- **WHEN** a stream traverses each
- **THEN** bytes and cancellation arrive in order.
- **AND** Peer connection mode, first-byte timing and cancellation receipt for each. If direct is unavailable on a provider, qualify only the observed relay route under an explicit scope.

#### Scenario: B03 R04

- **GIVEN** an authorized canary service on a separate test tenant
- **WHEN** a worker attempts the disallowed test route
- **THEN** no connection reaches it. Wrong client certificate, stale worker generation and admin paths are refused.
- **AND** Canary observer, fixed-path proxy records and peer configuration. Verify a permitted connection first to exclude a dead fixture. Use only controlled test endpoints.
