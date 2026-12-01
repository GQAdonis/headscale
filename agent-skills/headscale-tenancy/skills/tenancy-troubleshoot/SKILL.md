---
name: tenancy-troubleshoot
description: Diagnoses problems on the headscale multi-tenant control plane, from a tenant that is not Ready, a failing provisioning stage or a stuck deletion, to a device that cannot register or relay, by reading the Tenant's conditions and mapping each reason to its cause and fix. Use when the user says "the tenant is not ready", "tenant stuck", "StageFailed", "PurgeFailed", "tenant will not delete", "device cannot join the tenant", "what does this condition mean", or pastes a Tenant status.
license: BSD-3-Clause
compatibility: Requires bash, jq and kubectl with cluster-administrator access. Client checks use the tailscale CLI on the affected device.
metadata:
  author: GQAdonis
  version: "0.1.0"
---

# Troubleshoot the control plane

Start from the Tenant's conditions. They name the failing stage and why.

## 1. Read the state

```sh
scripts/tenant status <name>
```

- **No conditions at all:** the operator is not reconciling. Check `kubectl -n controlplane-system get pods` and the
  operator log; check the CRD exists (`kubectl get crd tenants.tenancy.know-me.tools`).
- **`Ready=False`, reason `StageFailed`:** the message names the stage and its reason. Go to step 2.
- **`Ready=False`, reason `Suspended`:** not a fault; `spec.suspend` is set.
- **`Deleting` present:** the tenant was deleted. `GracePeriod` and `Purging` are normal; `PurgeFailed` is in step 2.

## 2. Look the reason up

The stages run in order: `NamespaceReady`, `AddressesAllocated`, `DatabaseReady`, `InstanceReady`, `RouteReady`,
`AdminKeyReady`, `PreAuthKeyReady`. A failed stage stops the later ones, which show `Unknown` / `Pending`. Fix the first
one that is not `True`.

Every reason, its cause and its fix: [references/reasons.md](references/reasons.md).

## 3. Go one level down when the reason points there

```sh
kubectl -n tenant-<name> get pods,deploy,pvc,httproute
kubectl -n tenant-<name> describe pod -l app.kubernetes.io/name=headscale
kubectl -n tenant-<name> logs deploy/headscale --tail=100
kubectl -n controlplane-system logs deploy/controlplane-operator --tail=200 | grep <name>
kubectl -n controlplane-system get events --field-selector involvedObject.name=<name>
```

## 4. Device-side problems

| Symptom                                               | Check                                                                                         |
| ----------------------------------------------------- | --------------------------------------------------------------------------------------------- |
| `tailscale up` never completes, tenant is Ready       | `scripts/tenant health <name>`. If 200, a proxy in front of the Gateway is dropping the `/ts2021` protocol upgrade, or the Gateway's upgrade policy is not accepted. |
| Hostname does not answer at all                       | DNS for `<name>.<base-domain>` does not point at the Gateway, or the name clashes with another hostname on a shared Gateway. |
| Pre-auth key rejected, or "already used"              | The key in `tenant-preauth` is single-use and may be spent or expired. Mint one (`tenant-access` skill). |
| Registered, but no relay                              | `tenancy-relay` skill: DNS for the relay, its certificate, and the admission reason.           |
| Devices in one tenant cannot reach each other         | Check both are online and try `tailscale ping`. There is no policy to block them; look at the relay and at client firewalls. |
| Devices in two tenants cannot reach each other        | By design. Tenants are separate tailnets.                                                     |

## Rules

- Diagnose before changing anything. Reading conditions, logs and events is always safe; deleting pods, Secrets,
  RoleBindings or finalizers is not.
- Do not edit the address ledger ConfigMap `tenant-address-ledger`, a tenant's generated ConfigMap, or its Secrets. The
  operator overwrites or depends on them.
- A fix that touches Postgres directly (dropping a role, stamping ownership, reopening a database) needs the user's
  explicit go-ahead and the exact statement shown first.
- Never remove a Tenant's finalizer as a fix for `PurgeFailed`; it abandons the data and the address slot. Find the
  failing step instead.
- Report what you found, what you changed and what is still unknown. Say when a cause is a guess.
