## 1. W03 · Define isolated worker enrollment and a private inference bridge

- [ ] 1.1 Resolve prerequisites (W00) and bind the exact scope to a reviewed revision.
- [ ] 1.2 Headscale fork and bridge. Implement a disposable tenant recipe, one-use ephemeral enrollment, fixed private listener, mutual authentication and peer removal.

## 2. VLBV/BDD

- [ ] 2.1 Given a nonempty tenant or unverified isolation, when enrollment is requested, then the recipe refuses the join before issuing credentials.
- [ ] 2.2 Given the B01–B03 test design, when the operator reviews it, then a working positive control precedes replay, wrong-peer, stale-identity, admin-path and cross-tenant negatives. Direct and relay observations are separate.
- [ ] 2.3 Given loss of the control plane during removal, when the route is withdrawn, then identity cleanup remains pending until independent inventory confirms absence.

## 3. Disposition

- [ ] 3.1 Isolated topology and canary inventory, negative route cases and a cleanup procedure. No production operator changes.
- [ ] 3.2 Record gaps, original observations and rollback evidence. Never treat this document as permission to execute.
