# Tenant condition reasons

One table per condition. "Operator flag" means an argument of the `controlplane-operator` Deployment.

## Ready

| Reason        | Cause and fix                                                                                 |
| ------------- | --------------------------------------------------------------------------------------------- |
| `Succeeded`   | All stages are `True`.                                                                        |
| `StageFailed` | A stage is not `True`. The message names it and its reason; look it up below.                 |
| `Suspended`   | `spec.suspend` is set. Clear it to resume.                                                    |
| `InvalidName` | The name is not a valid or allowed tenant name. Use another name.                             |

## NamespaceReady

| Reason                 | Cause and fix                                                                                                    |
| ---------------------- | ---------------------------------------------------------------------------------------------------------------- |
| `NamespaceConflict`    | Namespace `tenant-<name>` exists and is not provably this Tenant's (missing the tenant label or the `tenant-uid` annotation with this Tenant's UID). Typical after a Tenant was deleted and recreated under the same name, or the namespace was made by hand. Remove the leftover namespace if it is not needed, or choose another name. |
| `NamespaceTerminating` | The namespace is being deleted. Wait.                                                                            |
| `RBACConflict`         | RoleBinding `controlplane-operator` in the namespace has a different `roleRef`. Delete it; the operator recreates it. |
| `APIError`             | A Kubernetes call failed; the message names it. A brief "waiting for RoleBinding" right after creation is normal. A lasting `Forbidden` means RBAC or an admission policy refused the operator. |

## AddressesAllocated

| Reason             | Cause and fix                                                                                              |
| ------------------ | ---------------------------------------------------------------------------------------------------------- |
| `PoolExhausted`    | No free `/22` or `/64` slot. Slots are held by existing tenants, tenants in their deletion grace period, and purged tenants during the quarantine. Wait for quarantine to end or remove tenants. |
| `AllocationFailed` | The ledger ConfigMap `controlplane-system/tenant-address-ledger` is corrupt or records a different pool. Do not edit it by hand; investigate the message. |

## DatabaseReady

| Reason                     | Cause and fix                                                                                         |
| -------------------------- | ----------------------------------------------------------------------------------------------------- |
| `AdminSecretNotConfigured` | The operator has no `--postgres-admin-secret`.                                                        |
| `AdminSecretMissing`       | Secret `controlplane-system/postgres-admin` does not exist. Create it (the install procedure does).   |
| `AdminSecretInvalid`       | The Secret lacks `host`, `user` or `password`, or a value is malformed. The message names the keys.   |
| `DatabaseUnavailable`      | Postgres is unreachable, refuses the admin login or timed out. Check the server, the credentials and the operator's egress NetworkPolicy. Retried. |
| `DatabaseRefused`          | Needs an administrator. Read the message: **capacity** (one more tenant would exceed the server's connections: raise `max_connections` or lower `--tenant-db-connection-limit`); **another tenant's objects** (role or database `hs_<name>` exists with a different owner stamp, typical after delete-and-recreate under one name: choose another name or remove the leftovers); or **invalid input**. |

## InstanceReady

| Reason                | Cause and fix                                                                                              |
| --------------------- | ---------------------------------------------------------------------------------------------------------- |
| `InstanceProgressing` | The pod is not available yet. `kubectl -n tenant-<name> describe pod`. Usual causes: the image cannot be pulled, the PVC is unbound (no default StorageClass), or the pod cannot reach Postgres. |
| `Upgrading`           | A new image is rolling out. `status.headscaleImage` shows the one still running. If it never finishes, inspect the pod. |
| `Suspended`           | Scaled to zero because the tenant is suspended.                                                            |
| `ConfigInvalid`       | The configuration cannot be rendered, or `spec.headscaleImage` is refused (not digest-pinned, or from a repository outside `--allowed-image-repositories`). Retrying does not help; fix the image or the operator flags. |
| `APIError`            | A Kubernetes call failed while applying a workload object.                                                 |

## RouteReady

| Reason                  | Cause and fix                                                                                            |
| ----------------------- | -------------------------------------------------------------------------------------------------------- |
| `GatewayAPIUnavailable` | The Gateway API CRDs are not installed. Install Envoy Gateway. Rechecked every 30 seconds.               |
| `RouteProgressing`      | The Gateway has not reported on the route yet. Check that Envoy Gateway runs and the Gateway is `Programmed`. |
| `RouteNotAccepted`      | The Gateway refused the route; the message carries its reason. Typical: the listener named by `--gateway-listener` does not exist or does not admit routes from tenant namespaces, or `--gateway` points at a different Gateway. If the operator log names the admission policy `tenant-route-hostnames`, its base domain does not match `--base-domain`. |

## AdminKeyReady

| Reason                    | Cause and fix                                                                                          |
| ------------------------- | ------------------------------------------------------------------------------------------------------ |
| `InstanceProgressing`     | No ready headscale pod yet.                                                                            |
| `InstanceUnreachable`     | The tenant's API did not answer, or answered an error. Common while its database is down; the operator mints no replacement key until the instance is healthy. Check the tenant pod log. |
| `AdminKeyBootstrapFailed` | `headscale apikeys create` could not run in the pod. Check RoleBinding `controlplane-operator` in the namespace and that `pods/exec` is allowed. |
| `AdminKeyExpirePending`   | A replaced key could not be expired yet. Retried; usually clears on its own.                           |
| `Suspended` (`Unknown`)   | Not checked while the tenant is suspended.                                                             |

## PreAuthKeyReady

| Reason                | Cause and fix                                                                    |
| --------------------- | -------------------------------------------------------------------------------- |
| `Pending`             | Waiting for an earlier stage.                                                    |
| `InstanceUnreachable` | The instance did not answer.                                                     |
| `PreAuthKeyFailed`    | The instance refused to create the user or the key. Check the tenant pod log.    |

## Deleting

| Status and reason       | Meaning                                                                                         |
| ----------------------- | ----------------------------------------------------------------------------------------------- |
| `True` / `GracePeriod`  | Normal. Quiesced; data kept until `status.purgeAfter`.                                          |
| `True` / `Purging`      | Normal. The purge is running, usually waiting for the namespace to disappear.                   |
| `False` / `APIError`    | A Kubernetes call in the quiesce step failed. Retried.                                          |
| `False` / `PurgeFailed` | A purge step failed. The finalizer stays, nothing later has run, and it is retried. See below.  |

### PurgeFailed, by step

The message reads `purge step <N> (<what>) failed: <cause>`.

| Step                              | Cause and fix                                                                                     |
| --------------------------------- | ------------------------------------------------------------------------------------------------- |
| 1, namespace delete guard         | The admission policy `tenant-namespace-identity` or its binding is missing or not enforcing. Reinstall it from `deploy/base`. Nothing has been dropped. |
| 1, drop database and role         | Postgres is unreachable or refuses the admin login. Restore access; the step resumes where it stopped. |
| 1, a dependent database           | Another tenant's database holds a grant to this tenant's role and cannot be cleaned. The message names it. May need a manual `ALTER DATABASE ... ALLOW_CONNECTIONS` as the Postgres admin; show the statement and get a yes first. |
| 2, delete namespace               | The guard broke between checks (as step 1), or the namespace is held by its own finalizers.       |
| 3, release address prefixes       | The address ledger is malformed or missing. Do not edit it; report the message.                   |
| 4, remove finalizer               | The API server refused the patch. Check the operator's RBAC on Tenants. Everything is already released. |

`skipped: not owned: ...` in the message is not a failure: the operator left an object that does not carry this Tenant's
ownership stamp. Remove it yourself if it is yours.

### Warning events to treat as tamper indicators

Read with `kubectl -n controlplane-system get events --field-selector involvedObject.name=<name>`.

| Event                         | Meaning                                                                                     |
| ----------------------------- | ------------------------------------------------------------------------------------------- |
| `DatabaseStampMissing`        | The tenant's database had lost its ownership stamp. It was still dropped, through its role. |
| `DatabaseStampForged`         | The database carried another tenant's stamp.                                                |
| `DependentDatabaseReopened`   | Another tenant's database refused connections while holding a grant to this role. It was opened, cleaned and closed again. |
| `DependentDatabaseLeftOpen`   | The same, but closing it again failed. Run the statement the event gives, as the Postgres admin. |
