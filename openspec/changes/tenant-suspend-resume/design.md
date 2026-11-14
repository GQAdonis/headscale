# Design: tenant-suspend-resume

## Context

See proposal.md.
- **Stage order:** the controller reconciles namespace → addresses → database → config/instance → admin key → pre-auth key → route.
- **Key rotation:** admin keys are re-minted only on a 401 from the instance. Pre-auth keys are replaced only when they expire unused (tenant-instance "Idempotent reconcile").
- **Delete flow:** change 3 added quiesce and purge.

## Goals / Non-Goals

**Goals:**
- Suspend stops the instance and denies relay admission.
- Resume restores the same node identities with no re-auth and no new keys.
- Delete always wins over suspend.

**Non-Goals:**
- Removing the route on suspend. The route stays, and the Gateway answers without a backend.
- Draining established DERP sessions.
- Scheduled suspend.

## Decisions

1. **Where suspend acts.**
   - The namespace, address, database and config stages still converge while suspended. They are cheap, keep Secrets current, and keep allocation stable.
   - The workload stage renders `replicas: 0`.
   - The admin-key and pre-auth-key stages are skipped: their conditions keep their last value and are never set to a failure reason. They need a running instance, and must not mint or rotate keys against a stopped one.
   - The route stage is unchanged.
2. **Conditions while suspended:**
   - `Suspended=True` (reason `Suspended`);
   - `Ready=False` (reason `Suspended`);
   - `InstanceReady` reflects zero replicas without reporting a failure.

   On resume, `Suspended` becomes `False`, and `Ready` returns to `True` only after every stage succeeds, as before.
3. **Resume keeps identity.** The PVC (noise private key) and the database are untouched during suspend, so restoring one replica brings back the same server identity and node records. Clients reconnect with the same node IDs and IPs and no re-auth. The key stages then verify the stored keys:
   - the admin key is re-minted only on a 401;
   - the pre-auth key follows the existing expiry rule.

   So a short suspend mints nothing.
4. **Delete takes precedence over suspend.** The reconcile checks `deletionTimestamp` before `spec.suspend`. Once deletion has started, the delete flow (change 3) owns replicas and conditions, and `suspend: false` cannot scale a deleting Tenant back up. `/verify` already keys off both fields (change 3, decision 10), so a deleting Tenant is denied whatever its suspend value.
5. **Relay deny.** It comes from the change 3 eligibility filter, which reads `spec.suspend` from the informer cache. This change does not modify `/verify`.

## Task ownership and acceptance

| Task | Role | Accepted when |
|---|---|---|
| 4.1 | controlplane-engineer | tenant-instance "Suspend and resume" (all scenarios, LC-4 oracle and control); envtest: suspend, resume, no new pre-auth key minted, and a deleting Tenant that stays at 0 after `suspend: false` |

There is no core-engineer task.

## Risks / Trade-offs

- [A long suspend crosses the pre-auth key's expiry] → On resume, the existing rule replaces an expired unused key exactly once. That is the defined behavior, not a regression.
- [Peer-to-peer paths survive suspend] → This is accepted and documented, as for upstream headscale downtime.
- [Stage skip hides a broken key] → The key conditions keep their last value, and `Ready` stays `False` while suspended. After resume, the stages run and surface any fault.

## Migration Plan

Additive. Tenants without `spec.suspend` behave as before. Rollback: unsuspend every Tenant before reverting the operator.
