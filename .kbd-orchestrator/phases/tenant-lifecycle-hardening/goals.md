# Goals: tenant-lifecycle-hardening

Seeded from: `multi-tenant-control-plane/reflection.md`
Created: 2026-11-13T20:59:51Z

## Reflection proposals — not adopted scope

These are suggestions carried forward from the previous reflection. They are
not requirements: blocking scope exists only once this phase's contract is
adopted (and any later change is a signed amendment).

`tenant-lifecycle-and-hardening`, with three priorities:

1. **Tenant lifecycle:** delete with retention (release the finalizer, the `/22` and the database), suspend, upgrade.
2. **Relay hardening:**
   - derper HA and certificate reload;
   - flood limiting in front of or inside the derper (upstream fix for `-accept-connection-limit`);
   - production DNS-01 validation with a named provider.
3. **Close the logged debt:** final-review WARNINGs, CI workflow wiring, a vendor-hash decision, and a re-review of the two harness-native slices cross-model.

### Detailed goal proposals (operator-invoked /kbd-new-phase, 2026-11-13)

- G-01: Tenant lifecycle beyond create: delete with retention (release the deletion finalizer, the /22 and /64 prefixes and the Postgres database/role under an explicit retention policy), suspend/resume, and per-tenant headscale version upgrade, each with OpenSpec deltas and acceptance scenarios.
- G-02: Shared relay hardening: derper high availability (more than one replica, stable node identity), certificate reload without manual restart, and flood limiting that does not crash the relay (upstream tailscale fix for -accept-connection-limit, a patched build, or a front proxy).
- G-03: Production TLS: validate cert-manager DNS-01 wildcard issuance end to end with a named DNS provider.
- G-04: Close the debt logged by multi-tenant-control-plane: final-review WARNINGs, CI workflow wiring into .github/workflows (kept out of upstream PRs), controlplane vendor-hash decision, REVOKE contention, Gateway API late discovery, refine-validate QA per change, and a cross-model re-review of the two harness-native slices.
- G-05: Boundary e2e extended with lifecycle and relay scenarios; all scenarios PASS on the final code with recorded evidence.

---

## Instructions

Review and refine the goals above before running `/kbd-assess`.
Add, remove, or clarify as needed. When ready:

```
/kbd-assess tenant-lifecycle-hardening
```
