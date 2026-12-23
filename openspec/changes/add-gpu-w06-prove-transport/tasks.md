## 1. W06 · Prove private streaming, cancellation and peer removal on isolated tenants

- [ ] 1.1 Resolve prerequisites (W03, W05) and bind the exact scope to a reviewed revision.
- [ ] 1.2 Network owner. Run a synthetic model stub through the real isolated Headscale deployment and bridge. Use controlled peers before renting compute.

## 2. VLBV/BDD

- [ ] 2.1 B01 · Given an empty isolated tenant, when a worker joins with a one-use ephemeral key, then the intended bridge reaches a private stub, the spent key fails on another controlled test identity and teardown removes the worker. Enrollment inventory, expected identity, connection transcript and final peer absence. Never preserve the secret itself.
- [ ] 2.2 B02 · Given controlled direct and relay-only fixtures, when a stream traverses each, then bytes and cancellation arrive in order. Peer connection mode, first-byte timing and cancellation receipt for each. If direct is unavailable on a provider, qualify only the observed relay route under an explicit scope.
- [ ] 2.3 B03 · Given an authorized canary service on a separate test tenant, when a worker attempts the disallowed test route, then no connection reaches it. Wrong client certificate, stale worker generation and admin paths are refused. Canary observer, fixed-path proxy records and peer configuration. Verify a permitted connection first to exclude a dead fixture. Use only controlled test endpoints.
- [ ] 2.4 Given an interrupted cleanup, when reconciliation resumes, then both test identities are accounted for, the route is withdrawn and no unrelated peer or tenant changes.

## 3. Disposition

- [ ] 3.1 **Gate B** proves the tested transport modes, peer isolation and identity cleanup.
- [ ] 3.2 Record gaps, original observations and rollback evidence. Never treat this document as permission to execute.
