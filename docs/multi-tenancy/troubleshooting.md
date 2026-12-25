# Troubleshooting

Start with the Tenant's conditions. `Ready=False` names the first failing stage, and later stages show `Pending`.

```sh
kubectl get tenant alpha -o jsonpath='{range .status.conditions[*]}{.type}{"\t"}{.status}{"\t"}{.reason}{"\t"}{.message}{"\n"}{end}'
kubectl -n controlplane-system logs deployment/controlplane-operator
kubectl -n tenant-alpha get all,networkpolicy,httproute
```

Condition messages and operator logs never contain keys or passwords. The operator retries failing stages itself:
transient failures with backoff, "needs an administrator" failures every five minutes. After you fix a cause you can wait
for the next retry or restart the operator (`kubectl -n controlplane-system rollout restart deployment/controlplane-operator`)
to retry at once.

## No conditions at all

The Tenant has no status.

- The operator is not running. Check `kubectl -n controlplane-system get pods`. Typical causes:
  - `--headscale-image is required` or `headscale image must be pinned by digest`: set a digest-pinned image through
    `controlplane-operator-config` ([Install](install.md#headscale)).
  - The pod cannot reach the API server because the base NetworkPolicy still has the placeholder `192.0.2.1/32`
    ([Install](install.md#api-server-egress)). The operator times out connecting to the API server.
- The CRD is not installed: `kubectl get crd tenants.tenancy.know-me.tools`.

## Reasons by condition

### Ready

| Reason        | Cause and fix                                                                                         |
| ------------- | ----------------------------------------------------------------------------------------------------- |
| `StageFailed` | A stage is not `True`. The message names it, for example `RouteReady is False (RouteNotAccepted): ...`. Look it up below. |
| `InvalidName` | The name is not valid or is reserved. This should be caught at admission; rename the Tenant. It is also reported by `NamespaceReady` when the derived namespace is not a `tenant-*` name. |

### NamespaceReady

| Reason                 | Cause and fix                                                                                              |
| ---------------------- | ---------------------------------------------------------------------------------------------------------- |
| `NamespaceConflict`    | Namespace `tenant-<name>` already exists and is not provably this Tenant's: it lacks the label `tenancy.know-me.tools/tenant=<name>` or the annotation `tenancy.know-me.tools/tenant-uid` with this Tenant's UID. It was created by someone else, before the Tenant, or by an older operator, or it belongs to a deleted Tenant of the same name. The operator never adopts it. If it is yours, annotate it once as described under [Upgrading an existing install](install.md#upgrading-an-existing-install); otherwise rename the Tenant or remove the stray namespace. |
| `NamespaceTerminating` | The namespace is being deleted. Wait for the deletion, then the operator proceeds.                           |
| `RBACConflict`         | RoleBinding `controlplane-operator` in the tenant namespace exists with a different `roleRef`. A roleRef is immutable and the operator does not replace it. Delete the RoleBinding and the operator recreates it: `kubectl -n tenant-<name> delete rolebinding controlplane-operator`. |
| `APIError`             | A Kubernetes API call failed. The message names the call. Right after a namespace is created you may see `waiting for RoleBinding ... to take effect`, which clears in seconds. A persistent `Forbidden` means the operator's RBAC or an admission policy refused it. Check the operator log. |

### AddressesAllocated

| Reason             | Cause and fix                                                                                                  |
| ------------------ | -------------------------------------------------------------------------------------------------------------- |
| `PoolExhausted`    | No free `/22` (or `/64`) slot is left in the pool. Slots are held by existing tenants, including those in their deletion grace period, and by purged tenants during `--prefix-quarantine`; the arithmetic is on [Limitations](limitations.md#address-pool-and-quarantine). The pool holds roughly four thousand slots; a larger pool is not configurable today. Slots free up as quarantine records expire. |
| `AllocationFailed` | The address ledger ConfigMap `controlplane-system/tenant-address-ledger` is corrupt, or its recorded pool does not match the operator's pool. Manual edits to the ledger are unsupported; do not edit it. Investigate the message and the ConfigMap's `tenancy.know-me.tools/address-pool` annotation. |

### DatabaseReady

| Reason                     | Cause and fix                                                                                              |
| -------------------------- | ---------------------------------------------------------------------------------------------------------- |
| `AdminSecretNotConfigured` | The operator was started without a Postgres admin Secret reference. Set `--postgres-admin-secret`.            |
| `AdminSecretMissing`       | The configured admin Secret does not exist. Create `controlplane-system/postgres-admin` ([Install](install.md#postgres)). Retried every 30 seconds. |
| `AdminSecretInvalid`       | The Secret lacks `host`, `user` or `password`, or holds a malformed value (port, sslmode). The message names the keys, never the values. |
| `DatabaseUnavailable`      | Provisioning failed, for example Postgres is unreachable, refuses the admin login or times out (statements are bounded at 30 seconds). Check the server, the admin credentials and the operator egress NetworkPolicy to Postgres. Retried with backoff. |
| `DatabaseRefused`          | The provisioner refused, and only an administrator can resolve it. See below.                               |

`DatabaseRefused` has several causes. Read the message:

- **Capacity.** `postgres connection capacity exhausted: ... exceed N usable connections`. Creating one more tenant role at
  `CONNECTION LIMIT k` would exceed `max_connections - superuser_reserved_connections - 5`. Raise `max_connections` on the
  server, lower `--tenant-db-connection-limit` (minimum 2), or remove unused `hs_*` roles. Existing tenants are not
  affected. See [sizing](install.md#sizing).
- **Foreign UID.** `database or role belongs to another tenant object`. Role or database `hs_<name>` already exists and is
  not provably this Tenant's: it carries another Tenant's UID, or it is unstamped and not attributable. This happens when a
  Tenant is deleted and recreated under the same name (the new object has a new UID), when an object was created by hand or
  by an older operator, and after an operator upgrade. The operator does not touch the role. If you know the database
  belongs to this Tenant, stamp the role as described in [Install](install.md#upgrading-an-existing-install). If not,
  choose another tenant name or drop the leftovers yourself.
- **Invalid input.** Invalid identifier, password, owner UID or connection limit. These indicate a configuration or
  admission problem rather than a database state; check the message.

### InstanceReady

| Reason                | Cause and fix                                                                                              |
| --------------------- | ---------------------------------------------------------------------------------------------------------- |
| `ConfigInvalid`       | The headscale configuration could not be rendered (for example an unsafe `server_url`) or the operator's instance settings are invalid. Retrying cannot help; correct the operator flags (`--base-domain`, `--derp-*`). It is also reported for an image that is refused: `spec.headscaleImage` is not digest-pinned, or its repository is not in `--allowed-image-repositories`. The message names the field and the allowed repositories, and the running Deployment is left untouched. Fix the Tenant or the flag. |
| `Suspended`           | Not a failure: `spec.suspend` is true and the Deployment is scaled to 0 ([Tenants](tenants.md#suspend-and-resume)). Clear `spec.suspend` to resume. |
| `Upgrading`           | A new `spec.headscaleImage` (or a changed operator image) is rolling out. `status.headscaleImage` shows the image still running. If it does not finish, look at the pod: `kubectl -n tenant-<name> describe pod`. |
| `InstanceProgressing` | The Deployment is not available yet. Check `kubectl -n tenant-<name> describe pod`. Usual causes: the headscale image cannot be pulled, the PVC is unbound (no default StorageClass, or set `--headscale-storage-class`), or the pod cannot reach Postgres because of the Postgres NetworkPolicy peer (`--postgres-namespace`, `--postgres-pod-selector`). |
| `APIError`            | A Kubernetes API call failed while applying a workload object. See `APIError` above.                        |

### RouteReady

| Reason                  | Cause and fix                                                                                            |
| ----------------------- | -------------------------------------------------------------------------------------------------------- |
| `GatewayAPIUnavailable` | The Gateway API CRDs (`HTTPRoute`, `gateway.networking.k8s.io/v1`) are not installed. Install Envoy Gateway (it ships them). The operator looks for the CRDs again every 30 seconds, so the route converges without a restart. |
| `RouteProgressing`      | The route exists but the Gateway has not reported on it yet. Check that Envoy Gateway runs and that `kubectl -n envoy-gateway-system get gateway tenants` shows `Programmed`. Resolves on its own. |
| `RouteNotAccepted`      | The Gateway reported `Accepted=False` or `ResolvedRefs=False`. The message carries the Gateway's own reason. Typical: the listener `https` does not exist or does not allow routes from tenant namespaces, `--gateway`/`--gateway-listener` differ from the Gateway you applied, or the namespace lacks the labels the Gateway's `allowedRoutes` selects. Fix the Gateway or the flags. Retried every five minutes. |

An admission policy (`tenant-route-hostnames`) rejects routes that claim another hostname, attach to another Gateway,
use filters, or live outside `tenant-<name>`. If the operator log shows that policy's name, the base domain in the policy
does not match `--base-domain`.

### AdminKeyReady

While a tenant is suspended this condition (and `PreAuthKeyReady`) is `Unknown` with reason `Suspended`, or keeps `True`.
It is not checked until the tenant resumes.

| Reason                    | Cause and fix                                                                                          |
| ------------------------- | ------------------------------------------------------------------------------------------------------ |
| `InstanceProgressing`     | No Ready headscale pod yet. Wait, or see `InstanceProgressing` above.                                   |
| `InstanceUnreachable`     | The instance's `/api/v1` did not answer, or answered an error other than 401. Common during a Postgres outage: headscale answers 401 to every authenticated call while its database is down, and the operator deliberately mints no replacement key until `/health` reports ready. Check the tenant pod log and Postgres. |
| `AdminKeyBootstrapFailed` | `headscale apikeys create` could not be run in the tenant pod, or its output was not an API key. If the exec failed, check that the operator holds the per-tenant RoleBinding (`kubectl -n tenant-<name> get rolebinding controlplane-operator`) and that the API server allows `pods/exec`. If the output was not a key, the image's CLI differs from what the operator expects: use an image built from this tree. A freshly minted key rejected by the instance also reports this. |
| `AdminKeyExpirePending`   | A replaced admin key could not be expired on the instance yet. Its identifier is kept in the annotation `tenancy.know-me.tools/admin-key-pending-expire` on Secret `headscale-admin` and expiry is retried. Usually the instance was briefly unreachable; it clears on retry. |

### SignInReady

Present only while `spec.signIn` is set ([Tenants](tenants.md#let-people-sign-in-with-an-account)). It never makes a tenant not
`Ready`, apart from the short restart that loads a change, and joined devices are not affected. `status.signIn` shows the setting in use.

| Reason                     | Cause and fix                                                                                          |
| -------------------------- | ------------------------------------------------------------------------------------------------------ |
| `SignInNotConfigured`      | No `issuer` in `spec.signIn` and no `--default-sign-in-issuer`. Set one.                                |
| `SignInSecretMissing`      | Secret `headscale-oidc` in the tenant namespace lacks the key named in the message. Create it; it is noticed within a minute. |
| `SignInServiceUnavailable` | The service did not answer. Retried every minute.                                                      |
| `SignInServiceRefused`     | The service answered but cannot be used, or its address is not public. The message says why.           |
| `SignInStarting`           | The instance is restarting, or started without reaching the service and will be restarted. If it stays, check that the tenant's pod can reach the service on port 443. |
| `InstanceUnreachable`      | The instance did not say whether sign-in is on. Retried.                                               |
| `APIError`                 | Secret `headscale-oidc` could not be read. Check ClusterRole `controlplane-tenant-workload`.           |

### AccessRulesReady

Present while `spec.access` or `spec.signIn` is set ([Tenants](tenants.md#limit-who-reaches-what)). It never makes a tenant not
`Ready`. Problems are retried every minute. Until it is `True`, the instance uses the rules it had before; if it had none, every
device reaches every other, and the message says so.

| Reason                | Cause and fix                                                                                               |
| --------------------- | ----------------------------------------------------------------------------------------------------------- |
| `AccessUnrestricted`  | People can sign in, and `spec.access` is not set: every device reaches every other. Set `spec.access`.      |
| `AccessRulesRefused`  | The instance did not accept the rules. Check the operator log and the tenant pod log. A policy may be at most 1 MiB.                       |
| `TenantUserAmbiguous` | Somebody signed in with the tenant's name as their username. Shares with `tenantDevices` are off until that user is renamed or removed; all other rules work. |
| `InstanceUnreachable` | The instance did not answer.                                                                                |
| `Pending`             | Waiting for the stage named in the message, or for the admin key.                                           |
| `Suspended`           | The rules are applied when the tenant resumes.                                                              |

### PreAuthKeyReady

| Reason                | Cause and fix                                                                                               |
| --------------------- | ----------------------------------------------------------------------------------------------------------- |
| `Pending`             | Waiting for an earlier stage, or the admin Secret has no key yet.                                           |
| `InstanceUnreachable` | The instance did not answer. See above.                                                                      |
| `PreAuthKeyFailed`    | The instance refused to create the tenant user or the pre-auth key (an unexpected status or response, or an authorization failure). Check the tenant pod log and the message. |

### Deleting

`Deleting` appears only on a Tenant that has been deleted. `DeletionNotSupported` is no longer reported; if you still see
it, the operator is an earlier build.

| Status and reason       | Meaning                                                                                                    |
| ----------------------- | ---------------------------------------------------------------------------------------------------------- |
| `True` / `GracePeriod`  | Expected. The tenant is quiesced and its data is kept until `status.purgeAfter`. Nothing to fix.           |
| `True` / `Purging`      | The grace period is over. The message says what the operator waits for, usually the namespace to disappear (its PVC and finalizers can take a while). |
| `False` / `APIError`    | The quiesce step failed, a Kubernetes API call named in the message. Retried.                              |
| `False` / `PurgeFailed` | A purge step failed. See below.                                                                            |

**PurgeFailed.** The message reads `purge step <N> (<what>) failed: <cause>; retrying, the finalizer is kept and nothing
later in the order has run`. The Tenant stays, the earlier steps stay done, and the step is retried with backoff. Read
the step and the cause:

```sh
kubectl get tenant alpha -o jsonpath='{range .status.conditions[?(@.type=="Deleting")]}{.reason}{"\t"}{.message}{"\n"}{end}'
kubectl -n controlplane-system logs deployment/controlplane-operator | grep alpha
```

| Step | Cause and fix                                                                                              |
| ---- | ---------------------------------------------------------------------------------------------------------- |
| 1 (namespace delete guard, checked before dropping database and role) | **Guard policy missing or not enforcing.** The message reads `purge step 1 (namespace delete guard, checked before dropping database and role hs_alpha) failed: namespace delete guard is not enforced: ...`. When the tenant's namespace still has to be deleted, the operator checks the guard before it drops the database, because the drop cannot be undone and a purge that stopped at step 2 would leave the tenant half-removed; nothing has been dropped yet. The cause names what is wrong: policy or binding `tenant-namespace-identity` not found; the cluster does not serve `ValidatingAdmissionPolicy` (below 1.30); `failurePolicy` not `Fail`, or no namespace `DELETE` match; the policy has `matchConditions`, `matchConstraints.excludeResourceRules`, a `namespaceSelector` or an `objectSelector` (each could exempt a namespace); the rule-5 validation that confines the operator's namespace deletes, or one of the variables it reads (`isDelete`, `oldT`, `oldUID`, `isOperator`), differs from what is shipped; the binding does not name the policy, lacks `Deny` or narrows `matchResources`. Reinstall `deploy/base/admission/tenant-namespace-identity.yaml` ([Install](install.md#rbac-and-admission)) and the purge resumes. Step 2 checks the guard again before the delete itself and reports the same causes. |
| 1 (drop database and role) | **Postgres unreachable**, or the admin login refused or timed out. The message says `drop hs_alpha on <host:port>` and which of the database and the role were already dropped. Check the server, the admin Secret ([Install](install.md#postgres)) and the operator's egress NetworkPolicy. Nothing is lost by waiting; the step resumes where it stopped. The same step reports the admin Secret reasons (`AdminSecretMissing`, `AdminSecretInvalid`) and a bounded lock wait that expired because another provisioning held the lock; both clear on retry. |
| 1 | **A dependent database cannot be cleaned.** The message names the database (for example `revoke role privileges in database "hs_bravo": …`). Before dropping role `hs_alpha` the operator removes its grants in every database that depends on it, opening a database that refuses connections and closing it again afterwards (Warning event `DependentDatabaseReopened`). In each of those databases its session first runs `SET ROLE NONE`, so a `role` default the database's owner set there does not apply; if the session still does not run as the admin, the message reads `admin session does not run as the admin role: ... in database "hs_bravo" ...` and nothing is run there. A persistent failure here is usually Postgres itself (permissions, timeouts); fix the cause and the purge resumes. Another tenant that holds a grant to `hs_alpha` and keeps changing its own database while the purge retries can hold the purge here; the message names its database. If closing a database again failed, see **DependentDatabaseLeftOpen** below. |
| 2 (delete namespace) | **Guard policy missing or not enforcing.** Usually reported at step 1 (above), before anything is dropped. It shows at step 2 only when the guard broke between the two checks; the message starts `namespace delete guard is not enforced` with the same causes as at step 1. Reinstall `deploy/base/admission/tenant-namespace-identity.yaml` ([Install](install.md#rbac-and-admission)). The operator will not delete a namespace without it. |
| 3 (release address prefixes) | **Malformed or missing ledger.** `release: ... address ledger is corrupt` means an entry of `controlplane-system/tenant-address-ledger` cannot be decoded, which includes a quarantine record whose release time lies more than five minutes in the future (the clock skew the operator tolerates). One bad entry stops every allocation and release, so all purges stall and new tenants may fail with `AllocationFailed`. `the address ledger is missing although status lists prefixes ...` means the ConfigMap was deleted: the purge is held, because without it the quarantine could not be recorded. Restore the ConfigMap from a copy; do not edit it by hand, which is unsupported. `allocation missing without quarantine: the address ledger holds no allocation for tenant alpha and no quarantine record for prefixes ...` means the ledger exists but holds neither the tenant's allocation nor the quarantine record its release would have written, so the prefixes the status lists were never quarantined: putting them back in the pool now could hand them to a new tenant while old clients still use them. The purge is held. Restore the ledger ConfigMap from a copy taken before the allocation went missing (it holds the allocation, and the purge then releases it into quarantine as usual). If no copy exists and you accept that the prefixes return to the pool without a quarantine, [emergency finalizer removal](tenants.md#emergency-finalizer-removal) ends the Tenant. |
| 4 (remove finalizer) | The API server refused the patch. Check the operator's RBAC on Tenants and any admission policy on them. By this step everything has been released: the database and role are dropped, the namespace is gone, and the prefixes are in quarantine. If the patch keeps failing for longer than `--prefix-quarantine` after the release, the retry can no longer find the quarantine record and stops at step 3 with `allocation missing without quarantine`. That message is then harmless: [emergency finalizer removal](tenants.md#emergency-finalizer-removal) is safe, because nothing is left to release. Check that `tenant-<name>` is gone and no `hs_<name>` database or role remains before you remove it. |

If a purge cannot be completed and you accept the consequences, [emergency finalizer removal](tenants.md#emergency-finalizer-removal)
ends the Tenant without releasing anything.

**Skipped objects.** A message with `skipped: not owned: ...` is not a failure. The operator left a database, role or
namespace that does not carry this Tenant's stamp, and the purge went on without it. Remove it yourself if it is yours.

**DependentDatabaseReopened and DependentDatabaseLeftOpen.** Warning events on the Tenant, in the operator's namespace:

```sh
kubectl -n controlplane-system get events --field-selector involvedObject.name=alpha,reason=DependentDatabaseLeftOpen
```

`DependentDatabaseReopened` names a database of another tenant that refused connections but held a grant to role
`hs_alpha`. The operator opened it to connections to revoke the grant and set it to refuse connections again. Refusing
connections after granting to another tenant's role is how a tenant would block that tenant's purge, so treat it as a
tamper indicator. No action is needed.

`DependentDatabaseLeftOpen` means the same, except that setting the database to refuse connections again failed: it now
accepts connections, which its owner had turned off. The event names the database and the command. Run it as the
Postgres admin, for example for `hs_bravo`:

```sh
psql "host=<host> user=<admin> dbname=postgres" -c 'ALTER DATABASE "hs_bravo" ALLOW_CONNECTIONS false'
```

The purge step that reported it failed and is retried; the retry does not close the database for you. The same manual
command is the fix when a tenant that holds a grant to `hs_alpha` changes its database while the purge retries and a
database is left accepting connections without this event: check `datallowconn` in `pg_database` for the database the
`PurgeFailed` message names.

**DatabaseStampMissing.** A Warning event on the Tenant, in the operator's namespace:

```sh
kubectl -n controlplane-system get events --field-selector involvedObject.name=alpha,reason=DatabaseStampMissing
```

It means database `hs_alpha` no longer carried the ownership stamp, and was dropped because its owner, role `hs_alpha`,
is stamped for this Tenant. The stamp is a comment on the database, which the tenant's own role can remove, so treat the event as a tamper
indicator. No action is needed for the purge itself.

!!! note "Verification status"

    Verified in the end-to-end run `20261114T204003Z` (2026-11-14). The failure cases above were exercised as follows:

    - Postgres unreachable (LC-6): the purge reports `PurgeFailed` naming step 1 (drop database and role), keeps the
      finalizer, the namespace and the allocation, and releases nothing.
    - Guard binding absent (SEC-13): `PurgeFailed` names the namespace delete guard at step 1, the namespace is not
      deleted and the database and role are still present.
    - Malformed ledger key (LC-8): `PurgeFailed` at step 3 (release address prefixes) with the allocation kept.
    - Missing or foreign stamp (SEC-10, SEC-14): the database is dropped and a Warning event `DatabaseStampMissing` or
      `DatabaseStampForged` is recorded.
    - A grant in another tenant's database (SEC-11) and a peer database set read-only, closed to connections or given a
      `role` setting (SEC-15): the purge completes. For the closed database the event `DependentDatabaseReopened` is
      recorded, the database is closed again and `DependentDatabaseLeftOpen` is not recorded.
    - Leader change mid-purge (LC-7): the new leader completes the purge.

    Not exercised: a `PurgeFailed` at step 2 or step 4, the missing-ledger and `allocation missing without quarantine`
    messages, and a `SkippedNotOwned` skip.

## Client problems

### The client cannot register: the `/ts2021` upgrade fails

**Symptom.** `tailscale up --login-server https://<name>.know-me.tools` never completes; the client log shows errors
dialing the control server (`noise dial` lines); the node never appears in the tenant; the Gateway's access log has no
`101` response for `/ts2021`. The tenant is Ready and `https://<name>.know-me.tools/health` answers.

**Cause.** The Tailscale control protocol starts as an HTTP `Upgrade` request named `tailscale-control-protocol`. Envoy
passes only the upgrade types its route lists. The shipped configuration lists `websocket` and
`tailscale-control-protocol` in BackendTrafficPolicy `tenants-upgrade`, offers HTTP/1.1 only through ClientTrafficPolicy
`tenants-https`, and has no `:80` listener. If either policy is not accepted, if another proxy or CDN sits in front and
strips or rejects the upgrade, or if HTTP/2 or HTTP/3 is negotiated on the listener, the upgrade fails.

**Fix.**

1. Check the policies are accepted:
   `kubectl -n envoy-gateway-system get backendtrafficpolicy/tenants-upgrade clienttrafficpolicy/tenants-https -o yaml`
   and look for `Accepted: True` in `status`.
2. Do not terminate TLS or proxy HTTP in front of the Gateway; point DNS straight at the `envoy-tenants` LoadBalancer.
3. Do not add `requestBuffer` or an HTTP/3 listener to the Gateway.
4. The procedure that proves the path with a stock headscale and a real client is `controlplane/hack/spike-ts2021/`;
   its README documents an EnvoyPatchPolicy fallback.

This symptom and fix are written from the Envoy Gateway configuration and its documentation. They have not yet been
confirmed against a recorded run.

### The client registers but cannot relay: no DERP

**Symptom.** `tailscale netcheck` shows no preferred DERP, or `tailscale debug derp know-me` fails; direct connections work
but relayed ones do not.

**Causes and fixes.**

- `derp.know-me.tools` resolves to the Gateway instead of the derper, or does not resolve. Check
  `getent hosts derp.know-me.tools` against `kubectl -n controlplane-derp get service derper`
  ([Install](install.md#dns)).
- The derper pod is down (`InvalidImageName` means the placeholder image was never pinned) or its certificate Secret
  `derp-tls` is not issued or has expired and the Deployment was not restarted ([Shared DERP](derp.md#certificate-renewal)).
- The client is denied by verification. The operator log has one line per decision. `rate_limited` means many clients
  share one address; `fail_closed` means a Ready tenant's headscale did not answer; `all_deny` or `no_tenants` means the
  node key is not registered in any Ready tenant ([Shared DERP](derp.md#decision-table)).
- `3478/udp` is not forwarded to the derper's LoadBalancer. STUN fails but relaying over 443 still works.

### The pre-auth key is rejected

The key in `tenant-preauth` is single-use and expires after 24 hours. Once used, it cannot register another node. Mint a
new one with the admin key ([Tenants](tenants.md#mint-more-pre-auth-keys)). A key from another tenant is always rejected;
tenants do not share credentials.
