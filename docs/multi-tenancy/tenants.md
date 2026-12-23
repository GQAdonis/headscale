# Tenants

A tenant is one `Tenant` object. Only cluster administrators create them. The name is the only required input and
everything else is derived from it (see [names and hostnames](index.md#names-and-hostnames)). The spec has two optional
fields: `suspend` (see [Suspend and resume](#suspend-and-resume)) and `headscaleImage` (see
[Upgrade a tenant's headscale](#upgrade-a-tenants-headscale)). An empty spec is valid.

## Create a tenant

```yaml title="alpha.yaml"
apiVersion: tenancy.know-me.tools/v1alpha1
kind: Tenant
metadata:
  name: alpha
```

```sh
kubectl apply -f alpha.yaml
kubectl wait --for=condition=Ready tenant/alpha --timeout=10m
kubectl get tenants
```

`kubectl get tenants` (short name `tnt`) shows the Ready condition's status and reason, the hostname, the IPv4 prefix
and the age. `kubectl get tenants -o wide` adds the IPv6 prefix. Several Tenants applied together are provisioned
concurrently (the operator reconciles two at a time by default) and receive disjoint prefixes.

The name must be a lowercase DNS label of at most 40 characters and not a reserved name; otherwise admission rejects the
object. If a name slips through (for example the CRD was installed without its validation rules), the operator reports
`InvalidName`.

## What happens

The operator works through seven stages in this order. A failing stage stops the later ones; they show `Unknown` with
reason `Pending` until it succeeds.

| Order | Condition            | What it means when `True`                                                                              |
| ----- | -------------------- | ------------------------------------------------------------------------------------------------------ |
| 1     | `NamespaceReady`     | Namespace `tenant-<name>`, its default-deny NetworkPolicy and the operator's RoleBinding exist.        |
| 2     | `AddressesAllocated` | The tenant holds an IPv4 `/22` and an IPv6 `/64`.                                                      |
| 3     | `DatabaseReady`      | Role and database `hs_<name>` exist; Secret `headscale-db` is written.                                 |
| 4     | `InstanceReady`      | ConfigMap, PVC, Deployment, Service and allow NetworkPolicies exist and the Deployment is available.   |
| 5     | `RouteReady`         | HTTPRoute `headscale` is accepted by the shared Gateway with its references resolved.                  |
| 6     | `AdminKeyReady`      | Secret `headscale-admin` holds an API key the instance accepts.                                        |
| 7     | `PreAuthKeyReady`    | The tenant user exists and Secret `tenant-preauth` holds a pre-auth key the instance knows.            |

`Ready` is `True` (reason `Succeeded`) only when all seven are `True`. Otherwise it is `False` with reason `StageFailed`
and a message that names the failed condition and its reason. While a tenant is suspended, `Ready` is `False` with reason
`Suspended`, even when another stage failed (the message then also names that stage), and the stages that need a
running instance are not run; see [Suspend and resume](#suspend-and-resume).
`Deleting` appears only after a deletion request; see [Delete a tenant](#delete-a-tenant). The reasons the lifecycle
adds are listed under [Conditions and reasons](#conditions-and-reasons).

Successful reconciles are idempotent: a Ready tenant is not rewritten, and a reconcile after an operator restart creates
no additional keys.

## Status

```sh
kubectl get tenant alpha -o yaml
```

| Field                       | Value                                                        |
| --------------------------- | ------------------------------------------------------------ |
| `status.namespace`          | `tenant-<name>`                                              |
| `status.databaseName`       | `hs_<name>` (hyphens become underscores)                     |
| `status.hostname`           | `<name>.know-me.tools`                                       |
| `status.magicDNSBaseDomain` | `<name>.ts.know-me.tools`                                    |
| `status.ipv4Prefix`         | The tenant's `/22` inside `100.64.0.0/10`; empty until allocated |
| `status.ipv6Prefix`         | The tenant's `/64` inside `fd7a:115c:a1e0::/48`; empty until allocated |
| `status.adminKeySecret`     | `headscale-admin` (the Secret name, never the key)           |
| `status.preAuthKeySecret`   | `tenant-preauth` (the Secret name, never the key)            |
| `status.purgeAfter`         | For a deleted Tenant, the time its data is purged; mirrors the `tenancy.know-me.tools/purge-after` annotation |
| `status.headscaleImage`     | The image the instance has fully rolled out; it changes only when a rollout completes |
| `status.observedGeneration` | The generation the status reflects                           |
| `status.conditions`         | `Ready` plus one condition per stage                         |

Keys and passwords never appear in status, events, condition messages or operator logs. The reasons you can see are
listed with causes and fixes on [Troubleshooting](troubleshooting.md).

## Keys and Secrets

All of a tenant's credentials live in Secrets in its namespace. Reading them requires access to that namespace; tenants
themselves have no Kubernetes access.

| Secret            | Keys                                                    | Purpose                                                    |
| ----------------- | ------------------------------------------------------- | ---------------------------------------------------------- |
| `headscale-admin` | `api-key`                                               | Admin API key of the tenant's headscale (all-access).      |
| `tenant-preauth`  | `preauth-key`, `login-server`                           | First pre-auth key; `login-server` is `https://<hostname>`. |
| `headscale-db`    | `HEADSCALE_DATABASE_POSTGRES_*` (host, port, name, user, pass, ssl) and `HEADSCALE_DATABASE_TYPE` | Database connection, injected into the instance as environment variables. |

Annotations on the Secrets record key identifiers (never values): `tenancy.know-me.tools/admin-key-id`,
`tenancy.know-me.tools/admin-key-pending-expire`, `tenancy.know-me.tools/preauth-key-id`,
`tenancy.know-me.tools/preauth-key-expires`, and `tenancy.know-me.tools/tenant-uid` (the owning Tenant's UID).

!!! warning "Do not print keys"

    Do not paste keys into tickets or shell history, and do not run commands that echo them. The examples below put
    values in files or shell variables and pass them to the next command through a file or a pipe.

### The pre-auth key

The operator mints one pre-auth key per tenant. It is single-use and not ephemeral, and it expires after 24 hours by
default (`--preauth-key-expiration`). Reconciles follow these rules:

- A key the instance still knows and that has not expired is kept, **including a used one**. The operator does not mint
  a replacement after the first node joins.
- A key that expired, or that the instance no longer knows, is replaced.
- Further clients need keys you mint with the admin key (below).

So once the first node has joined, `tenant-preauth` holds a used key you cannot reuse; mint more with the admin key. Until
then, an unused key is always present (and is replaced every 24 hours if nobody uses it).

### The admin key

The admin API key (`api-key`) is minted by running `headscale apikeys create` in the tenant pod. It lasts 90 days by
default (`--api-key-expiration`). The operator replaces it only when the instance rejects it (401) **and** the instance
reports healthy; a database outage also produces 401, and the operator does not mint during one. The replaced key is
expired on the instance, and its identifier stays in `admin-key-pending-expire` until that succeeds (reason
`AdminKeyExpirePending`). Replacement happens on a later reconcile of the Tenant, not on a timer, so an expired key can
stay in the Secret until the next reconcile.

### Read a key

Write the pre-auth key to a private file instead of printing it:

```sh
umask 077
kubectl -n tenant-alpha get secret tenant-preauth -o jsonpath='{.data.preauth-key}' | base64 -d > preauth.key
```

The same pattern reads `headscale-admin` (`{.data.api-key}`). Delete the file when you are done.

## Join a client

Install a Tailscale client (v1.84.0 or later, as for headscale 0.30) and register it against the tenant's hostname. Keep
the key out of the process list by passing it as a file:

```sh
tailscale up --login-server "https://alpha.know-me.tools" --auth-key "file:$PWD/preauth.key" --hostname my-laptop
```

The server certificate must be one the client trusts. In production that is the ACME wildcard certificate. With the dev
overlay it is the dev CA (`controlplane-dev-ca` in the `cert-manager` namespace, key `ca.crt`), which you must trust on
the client.

Clients of one tenant see each other, subject to that tenant's policy. Clients of different tenants cannot see or reach
each other; their tailnets are disjoint. After a join, the node appears in the tenant, `tailscale status` lists its peers, and relayed traffic uses
the shared DERP region `know-me` (see [Shared DERP](derp.md)).

### Mint more pre-auth keys

Use the tenant's own API with the admin key. The API is served at `https://<name>.know-me.tools/api/v1`; the pre-auth key
belongs to the tenant user, which is named like the tenant. Pass the Authorization header on stdin so the key is not on a
command line:

```sh
t=alpha
host="https://$t.know-me.tools"
admin=$(kubectl -n "tenant-$t" get secret headscale-admin -o jsonpath='{.data.api-key}' | base64 -d)

# the tenant user's ID
printf 'header = "Authorization: Bearer %s"\n' "$admin" \
  | curl -sS -K - "$host/api/v1/user?name=$t"
```

The response lists `users`; take the `id` of the user named `$t`. Then create a key (single-use, not ephemeral, valid for
two hours here):

```sh
uid=<id from the previous call>
exp=$(date -u -d '+2 hours' +%Y-%m-%dT%H:%M:%SZ)    # GNU date; on macOS: date -u -v+2H +%Y-%m-%dT%H:%M:%SZ
body=$(printf '{"user":"%s","reusable":false,"ephemeral":false,"expiration":"%s"}' "$uid" "$exp")
printf 'header = "Authorization: Bearer %s"\nheader = "Content-Type: application/json"\n' "$admin" \
  | curl -sS -K - -X POST -d "$body" "$host/api/v1/preauthkey"
```

The new key is in `preAuthKey.key` of the response. Write it to a file and pass it as `--auth-key file:...`. Pipe the
response through `jq -r .preAuthKey.key > key.file` rather than reading it on screen. `unset admin` afterwards.

The same API manages nodes (`GET /api/v1/node`), users, policy and the rest of headscale's HTTP API. See the
[API reference](../ref/api.md).

!!! note "Confirmed in the boundary run"

    The paths and request bodies above are the ones the end-to-end harness sends (`controlplane/hack/e2e/lib/bringup.sh`);
    the boundary run `20261113T080854Z` (2026-11-13) minted each tenant's second client key this way and joined the client
    with it. The run `20261114T204003Z` (2026-11-14) ran the same harness again and SC-1 to SC-11 passed (REG-1).

## Let people sign in with an account

By default a device joins with a key or an administrator's command. With `spec.signIn`, people on a list can also join by
signing in with an account of an OpenID Connect service, such as Ory. Ory is the service we support; others that follow the
standard should work. Keys and commands keep working either way, so a wrong setting cannot lock you out.

1. At the service, register a client for this tenant only. Allow the authorization code flow with a client secret, the
   scopes `openid profile email` and the return address `https://<tenant>.<base-domain>/oidc/callback`.
2. Store the client secret in the tenant's namespace. This asks for it without showing it or keeping it in your shell
   history:

    ```bash
    read -rs -p 'Client secret: ' S; echo
    printf %s "$S" | kubectl -n tenant-acme create secret generic headscale-oidc --from-file=client_secret=/dev/stdin
    unset S
    ```

3. Turn sign-in on, naming who may join:

    ```bash
    kubectl patch tenant acme --type=merge -p '{"spec":{"signIn":{"clientID":"<client id>","allowedEmails":["sam@example.com"]}}}'
    kubectl get tenant acme -o jsonpath='{.status.conditions[?(@.type=="SignInReady")]}'
    ```

    The instance restarts once. `SignInReady` is `True` when it runs with the service. That does not prove the client ID and
    secret are right, so sign in once yourself.

| Field             | Meaning                                                                                                   |
| ----------------- | --------------------------------------------------------------------------------------------------------- |
| `issuer`          | The service's `https` address, spelled exactly as the service spells it. Empty: `--default-sign-in-issuer`. |
| `clientID`        | The client registered for this tenant.                                                                    |
| `clientSecretKey` | The key in Secret `headscale-oidc` that holds the client secret. Default `client_secret`.                 |
| `allowedEmails`   | The people who may join, spelled as the service reports them, capital letters included.                   |
| `allowedDomains`  | Or: everyone with an email address at these domains.                                                      |

Fill in one of the two lists. Neither is refused, because headscale would then admit everyone with an account. Both are
refused, because headscale would then require a match in both. Only email addresses the service has verified count.

**Before you let in anyone else, [limit who reaches what](#limit-who-reaches-what).** Until you do, every device in the tenant
reaches every other.

**Removing a person** from the list stops new sign-ins. It does not remove devices they already joined: delete those with
`headscale nodes delete`.

**Changing the service.** Add the new secret to `headscale-oidc` under a second key, then set `issuer`, `clientID` and
`clientSecretKey` together. The operator checks the new service first and keeps the previous one
until the check passes, without the people you removed; `status.signIn` shows what is in use. People get new identities at the new service, so update policy
rules that name them.

**When the service is down,** joined devices stay connected and only new sign-ins fail. An instance that started during the
outage is restarted when the service answers again. Like every restart, this makes the tenant not `Ready` for a moment. If the
restarts do not help, for example because the tenant's pod cannot reach the service, the waits between them grow from ten
minutes to a day.

**Turning it off:** `kubectl patch tenant acme --type=merge -p '{"spec":{"signIn":null}}'`.

While sign-in is on, the tenant's pod may open connections to public addresses on port 443. Kubernetes network policies
cannot limit this to one host name.

## Limit who reaches what

Without `spec.access`, every device in a tenant reaches every other. With it, even empty, each person reaches only their own
devices, plus what you list:

```bash
kubectl patch tenant acme --type=merge -p '{"spec":{"access":{
  "administrators": ["sam@example.com"],
  "shares": [{"people": ["alex@example.com"], "devicesOf": ["sam@example.com"]}]
}}}'
kubectl get tenant acme -o jsonpath='{.status.conditions[?(@.type=="AccessRulesReady")]}'
```

| Field                    | Meaning                                                                                          |
| ------------------------ | ------------------------------------------------------------------------------------------------ |
| `administrators`         | People who reach every device.                                                                   |
| `shares[].people`        | People who get access to the devices named in the same share, on every port.                     |
| `shares[].devicesOf`     | The people whose devices are shared.                                                             |
| `shares[].tenantDevices` | `true` shares the devices joined with a key or an administrator's command.                       |

- **Devices joined with a key or a command belong to the tenant, not to a person.** They reach each other. The person who set
  one up does not reach it from their own devices unless they are an administrator or a share says so.
- Access goes one way: a share lets `people` open connections, not the other side.
- Name people by email address, spelled as the sign-in service reports it. A rule starts to work within about a minute after
  the person first signs in; their own devices work at once.
- Setting `access` for the first time, or removing it, restarts the instance once. Changing the rules does not.
- **The rules count only once `AccessRulesReady` is `True`.** Until then the instance uses the rules it had before, or none if it
  had none. That includes a tenant that is resumed after you changed its rules.
- If somebody's email address moves to a different account, delete the old account's devices from the tenant. They keep the
  old access until that account signs in again.
- Devices with a tag belong to nobody: only administrators reach them.
- Only administrators reach subnet routes and can use exit nodes while `access` is set.
- The operator owns the policy while `access` is set. A policy stored through the API is replaced within about a minute.

The operator writes people into the policy by their permanent identity at the sign-in service. A username somebody chose for
themselves gives no access, even if it is an administrator's email address.

To let every device reach every other again: `kubectl patch tenant acme --type=merge -p '{"spec":{"access":null}}'`.

## Delete a tenant

Deleting a Tenant is a two-phase operation: the tenant is stopped at once and its data is kept for a grace period, then
everything is destroyed. The destruction is irreversible.

```sh
kubectl delete tenant alpha --wait=false
```

Use `--wait=false`: without it `kubectl` waits for the object to disappear, which takes the whole grace period.

### What happens immediately

When the deletion timestamp is set, the operator takes over the Tenant. The provisioning stages no longer run, and
`spec.suspend` and any other spec change are ignored. Within seconds it:

- records `tenancy.know-me.tools/purge-after` (an RFC 3339 time) on the Tenant and mirrors it in `status.purgeAfter`;
- deletes the HTTPRoute `headscale`, so `https://alpha.know-me.tools` is no longer routed;
- scales the Deployment `headscale` to 0 replicas;
- sets the tenant's database role to `NOLOGIN`, so the credential kept in the tenant namespace cannot open a session;
- sets `Deleting=True` with reason `GracePeriod`.

The shared relay denies the tenant's nodes from the same moment: `/verify` stops asking a deleting tenant and cached
admits that tenant gave are dropped. The deny is counted with reason `tenant_deleting` (see
[Shared DERP](derp.md#decision-table)).

These stay in place during the grace period: the namespace `tenant-alpha` with its PVC (the noise key) and Secrets, the
database and role `hs_alpha`, and the address prefixes. The operator repeats the stop steps on every reconcile, so a
route or replica that someone restores is removed again.

```sh
kubectl get tenant alpha -o jsonpath='{.status.purgeAfter}{"\n"}'
kubectl get tenant alpha -o jsonpath='{range .status.conditions[?(@.type=="Deleting")]}{.status}{"\t"}{.reason}{"\t"}{.message}{"\n"}{end}'
```

!!! warning "What deletion does not stop"

    A node that already holds a DERP session on the shared relay keeps it until it disconnects, and direct
    peer-to-peer paths between the tenant's nodes keep working without the control plane. Only new relay admissions are
    denied. See [Limitations](limitations.md#accepted-risks) (A4).

### The grace period

`--deletion-grace-period` (default `168h`, see [Install](install.md#operator-flags)) sets how long data is kept. The
purge time follows these rules:

- It is never earlier than `deletionTimestamp + grace period`. An operator restart does not move it.
- The first time the operator quiesces a deletion it also never starts earlier than `now + grace period`. A Tenant that
  was deleted under an operator without this lifecycle (it sat in `Terminating` with `DeletionNotSupported`) therefore
  gets a full grace period from its first reconcile after the upgrade.
- You can extend it, never shorten it. Patch the annotation to a later time; the operator then records the new time in
  `status.purgeAfter` and the extension cannot be undone:

  ```sh
  kubectl annotate tenant alpha tenancy.know-me.tools/purge-after=2026-12-31T00:00:00Z --overwrite
  ```

- An earlier time, a time set before the deletion, or a value that is not RFC 3339 is overwritten with the real purge
  time. Changing `--deletion-grace-period` later moves `deletionTimestamp + grace period`: a longer value extends
  a grace period in progress; a shorter one never takes back time already recorded.

The grace period is a retention window, not an undo. There is no supported way to cancel a deletion or restore a Tenant
from its retained data.

### The purge

Once `purgeAfter` has passed, the operator purges in this order. Each step first checks what exists, so a restart or a
change of leader resumes at the first unfinished step. A later step never runs before the earlier one is confirmed.

| Step | Action                                                                                                                                                         |
| ---- | -------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 1    | Terminate the sessions of database `hs_alpha` and role `hs_alpha`, drop the database, revoke what the role owns or was granted in other databases, drop the role. |
| 2    | Delete namespace `tenant-alpha` and wait until it no longer exists. This removes the PVC, the Secrets and every other object in the namespace, including objects an administrator added. |
| 3    | Release the IPv4 `/22` and the IPv6 `/64` together into quarantine (see [Limitations](limitations.md#address-pool-and-quarantine)). |
| 4    | Remove the finalizer `tenancy.know-me.tools/deletion-guard`. The Tenant disappears and a `Purged` event is recorded.                                           |

While it runs, `Deleting` is `True` with reason `Purging`; the message says what the operator is waiting for.
Step 2 refuses to run unless the admission policy `tenant-namespace-identity` and its binding are installed and
enforcing for namespace deletes (see [Install](install.md#rbac-and-admission)).

**Objects the Tenant does not own are skipped.** The operator drops a database or role only when it carries this Tenant's
UID stamp, and deletes the namespace only when it carries the Tenant's label and UID annotation. Anything else is left
in place, and the purge goes on. Each skip is written to the `Deleting` message as `skipped: not owned: ...` and
recorded as a `SkippedNotOwned` event. A leftover is yours to inspect and remove.

Events about a Tenant are written to the operator's namespace:

```sh
kubectl -n controlplane-system get events --field-selector involvedObject.name=alpha
```

Reasons you can see are `SkippedNotOwned`, `DatabaseStampMissing` and `DatabaseStampForged` (the database had lost its
stamp, or carried another tenant's stamp, and was dropped through its owner role; both are tamper indicators),
`DependentDatabaseReopened` (another tenant's database refused connections but held a grant to this tenant's role; it
was opened to revoke the grant and set to refuse connections again), `DependentDatabaseLeftOpen` (the same, but setting
it to refuse connections again failed, so it now accepts connections; the event names the database and the
`ALTER DATABASE ... ALLOW_CONNECTIONS false` to run as the Postgres admin, see
[Troubleshooting](troubleshooting.md#deleting)), `Purged` and `ImageChanged`. Events expire after the cluster's event
retention, so read them while you need them.

### When the purge fails

If a step fails, `Deleting` becomes `False` with reason `PurgeFailed`, the message names the step, the finalizer stays,
and the operator retries with backoff. Nothing later in the order has run. Causes and fixes are on
[Troubleshooting](troubleshooting.md#deleting).

### Emergency finalizer removal

Removing the finalizer by hand ends the Tenant object at once and **skips the purge**. Use it only when a purge cannot
be completed and you accept the consequences:

```sh
kubectl patch tenant alpha --type=merge -p '{"metadata":{"finalizers":null}}'
```

- Nothing is released. The namespace, instance, PVC, Secrets, database and role stay, and you remove them yourself:
  delete the namespace `tenant-alpha`, and drop database `hs_alpha` and role `hs_alpha` as the Postgres admin.
- The address prefixes are **not quarantined**. The allocation stays in the ledger ConfigMap `tenant-address-ledger`,
  keyed by tenant name, as a live allocation. Editing the ledger by hand is unsupported, so the slot stays held.
- A new Tenant with **the same name** inherits those prefixes with no quarantine. It gets no data from the old one:
  the namespace and database carry the old Tenant's UID, so the new Tenant stops at `NamespaceConflict` or
  `DatabaseRefused` until the leftovers are removed (see [Troubleshooting](troubleshooting.md)).
- A Tenant that is still within its grace period loses that window.

!!! note "Verification status"

    Verified in the end-to-end run `20261114T204003Z` (2026-11-14; Kubernetes 1.35 on k3d 5.9.0, cert-manager v1.21.3,
    Envoy Gateway v1.9.3, two operator replicas, `--deletion-grace-period=90s`, `--prefix-quarantine=720h`), 36 of 36
    scenarios passing:

    - **Quiesce (LC-1).** After `kubectl delete tenant`, within 60 seconds `Deleting` is `True`/`GracePeriod`, the
      Deployment has 0 replicas, the HTTPRoute is gone and the hostname no longer answers `/health` with 200. The
      database and role are kept, with the role `NOLOGIN`, and so are the namespace and the PVC. A live tenant's key
      is still admitted at the relay in the same window.
    - **Purge (LC-2).** After `purgeAfter`, the Tenant and its namespace are gone, no database or role `hs_<name>`
      remains, the ledger holds no allocation and exactly one quarantine record carries the tenant's former `/22` and
      `/64`.
    - **Grace clock (LC-9).** A Tenant created with `purge-after` set to the year 2000 still gets a `purgeAfter` at least
      `deletionTimestamp + grace period`, and patching the annotation back to 2000 during the grace period does not
      bring the purge forward.
    - **Failures (LC-6, LC-7, LC-8).** With operator egress to Postgres blocked, the purge stops at step 1 with
      `PurgeFailed`, keeps the finalizer, the namespace and the allocation, and releases nothing. Killing the leader
      after the database is dropped and while the namespace is terminating, the new leader finishes the purge and
      records exactly one quarantine record. A malformed ledger key holds the purge at step 3 with the allocation kept.
    - **Guard and tamper resistance (SEC-9, SEC-13, SEC-10 to SEC-15).** A server-side dry-run delete as the
      operator of `default`, of a namespace not named `tenant-<name>` and of an unlabelled `tenant-*` namespace is
      refused. With the binding
      removed, the purge stops with `PurgeFailed` before dropping anything. A nulled database stamp, a forged stamp, a
      grant in another tenant's database and a peer database set read-only, closed to connections or given a `role`
      setting do not wedge the purge.

    The relay checks in LC-1 and LC-4 were answered by one of the two operator replicas, because the derper's `/verify`
    client keeps a single connection. The deny reason `tenant_deleting` is recorded per replica (see
    [Shared DERP](derp.md#decision-table)). Not exercised: the grace period at its default of `168h` (the run used
    `90s`), a `SkippedNotOwned` skip, the `ImageChanged` event, and a `DependentDatabaseLeftOpen` outcome (SEC-15 checks
    only that it is not recorded).

## Suspend and resume

Suspending stops a tenant's headscale without deleting anything.

```sh
kubectl patch tenant alpha --type=merge -p '{"spec":{"suspend":true}}'
kubectl wait --for=condition=Suspended tenant/alpha --timeout=2m
kubectl get tenant alpha -o jsonpath='{range .status.conditions[*]}{.type}{"\t"}{.status}{"\t"}{.reason}{"\n"}{end}'
```

`Suspended` becomes `True` (reason `Suspended`), `Ready` becomes `False` with reason `Suspended`, and `InstanceReady`
is `False` with reason `Suspended`. This is not a stage failure.

**What stops**

- The Deployment `headscale` is scaled to 0. The tenant's control plane is down: no registrations, no map updates, no API.
- The shared relay denies the tenant's nodes. New admissions are refused with reason `tenant_suspended`, and cached
  admits from the tenant are dropped.
- The stages that need a running instance (`AdminKeyReady`, `PreAuthKeyReady`) are not run. No key is checked, minted,
  rotated or expired. A condition that was `True` keeps its value; otherwise it shows `Unknown` with reason `Suspended`.

**What persists**

- The namespace, PVC, Secrets, database, role and address prefixes. The database role keeps `LOGIN` and the admin API
  key stays valid; nothing answers them.
- The HTTPRoute `headscale`. The hostname still routes to the Gateway, which has no backend to send to.
- Established DERP sessions and direct peer-to-peer WireGuard paths between the tenant's nodes. Suspend is **not a
  data-plane cutoff**: nodes that can already reach each other keep doing so until their keys, or their last netmap,
  stop being usable. See [Limitations](limitations.md#accepted-risks) (A13).

Suspension ends when the Tenant is deleted: once the deletion timestamp is set, `spec.suspend` is ignored and the
deletion flow runs.

### Resume

```sh
kubectl patch tenant alpha --type=merge -p '{"spec":{"suspend":false}}'
kubectl wait --for=condition=Ready tenant/alpha --timeout=10m
```

The Deployment returns to one replica on the same PVC and database. `Suspended` becomes `False` with reason `Resumed`
(it stays on the object for a Tenant that was ever suspended). Once the instance is available the key stages check the
stored keys under the usual rules: a key the instance still accepts is kept and nothing is minted. A pre-auth key that
expired during the suspension is replaced as usual. Nodes keep their IDs and addresses and reconnect without
registering again.

!!! note "Verification status"

    Verified in the end-to-end run `20261114T204003Z` (2026-11-14; see [Delete a tenant](#delete-a-tenant) for the
    environment), scenario LC-4. Within 60 seconds of `spec.suspend: true`, `Suspended` is `True`, `Ready` is `False`
    with reason `Suspended` and the Deployment has 0 replicas. The registered node key of a suspended tenant's client is
    refused at the relay with the deny reason `tenant_suspended`, and the counter rises by the number of probes. In the
    same window another tenant's key is still admitted, its clients still reach each other and its pod is unchanged.
    After `spec.suspend: false` the tenant's two clients are online with the same node IDs, keys and addresses, the
    pre-auth key identifier annotation is unchanged and the key is admitted again. As the derper's `/verify` client keeps
    a single connection, both denies were answered by one of the two operator replicas, the one that had admitted the key
    before; the attributed reason is per replica.

## Upgrade a tenant's headscale

By default every tenant runs the operator's `--headscale-image`. To move one tenant to a different headscale build, set
`spec.headscaleImage`:

```sh
kubectl patch tenant alpha --type=merge \
  -p '{"spec":{"headscaleImage":"registry.example.com/headscale@sha256:<64 lowercase hex>"}}'
kubectl get tenant alpha -o jsonpath='{.status.headscaleImage}{"\n"}'
```

Rules:

- The value must be pinned by digest, `<repo>[:tag]@sha256:<64 lowercase hex>`; admission rejects anything else. The
  existence of the image is not checked.
- Its repository must be in `--allowed-image-repositories`. With that flag empty, only the repository of
  `--headscale-image` is allowed. The default image itself is always allowed. An image that is refused leaves the
  Deployment untouched and reports `InstanceReady=False` with reason `ConfigInvalid`.
- Clearing the field returns the tenant to the operator's image, which is itself an image change.

Only that tenant restarts: its Deployment (strategy `Recreate`) replaces the single pod, so its control plane is
interrupted for the duration. `InstanceReady` is `False` with reason `Upgrading` while the new image rolls out over a
different one that was running before. `status.headscaleImage` keeps the previous image until the rollout is complete
and then shows the new one. A suspended tenant does not roll out, so the field keeps its value until it resumes. An
`ImageChanged` event records each change in `controlplane-system`.

Tenants without an override follow `--headscale-image`: changing that setting restarts all of them, with no ordering or
canary. To stage a rollout, set `spec.headscaleImage` on one tenant first.

!!! warning "Roll forward only"

    headscale database migrations only move forward. Pointing a tenant back to an older image after the newer one has
    migrated its database is not blocked, and is not supported. If a new image does not start, fix forward with another
    image. The operator takes no backup before an upgrade (see [Limitations](limitations.md#tenant-lifecycle)).

!!! note "Verification status"

    Verified in the end-to-end run `20261114T204003Z` (2026-11-14), scenarios LC-5 and SEC-12. Setting
    `spec.headscaleImage` on one tenant to a second build changed only that tenant's Deployment image;
    `status.headscaleImage` reported the new image after the rollout, `Ready` returned to `True`, the tenant's two clients
    came back with the same node IDs, keys and addresses, and another tenant's pod UID and image were unchanged. A value
    without a digest was rejected at admission and left the Tenant unchanged. An override from a repository outside
    `--allowed-image-repositories` was admitted by the CRD (it was digest-pinned) and then refused by the operator:
    `InstanceReady=False` with reason `ConfigInvalid`, naming the repository, with the Deployment image and generation
    unchanged. Not exercised: a rollback to an older image, and the effect of changing `--headscale-image` on every
    tenant.

## Conditions and reasons

The conditions added by the lifecycle, beyond the seven stages and `Ready`:

| Condition       | Status and reason          | Meaning                                                                                 |
| --------------- | -------------------------- | --------------------------------------------------------------------------------------- |
| `Deleting`      | `True` / `GracePeriod`     | Quiesced; data is kept until `status.purgeAfter`.                                       |
| `Deleting`      | `True` / `Purging`         | The grace period is over and the purge is running or waiting for the namespace.         |
| `Deleting`      | `False` / `PurgeFailed`    | A purge step failed. The finalizer is kept and the step is retried.                     |
| `Deleting`      | `False` / `APIError`       | The quiesce step failed (a Kubernetes API call). Retried.                               |
| `Suspended`     | `True` / `Suspended`       | `spec.suspend` is true.                                                                 |
| `Suspended`     | `False` / `Resumed`        | `spec.suspend` was cleared on a Tenant that had been suspended.                         |
| `Ready`         | `False` / `Suspended`      | The tenant is suspended.                                                                |
| `InstanceReady` | `False` / `Suspended`      | The Deployment is scaled to 0 because the tenant is suspended.                          |
| `InstanceReady` | `False` / `Upgrading`      | A new headscale image is rolling out.                                                   |
| `InstanceReady` | `False` / `ConfigInvalid`  | Includes a `spec.headscaleImage` that is outside `--allowed-image-repositories`.        |
| `SignInReady`   | see [Troubleshooting](troubleshooting.md#signinready) | Present only with `spec.signIn`. Never affects `Ready`. |
| `AccessRulesReady` | see [Troubleshooting](troubleshooting.md#accessrulesready) | Present with `spec.access` or `spec.signIn`. Never affects `Ready`. |
| `AdminKeyReady`, `PreAuthKeyReady` | `Unknown` / `Suspended` | Not checked while the tenant is suspended (a `True` value is kept). |

`DeletionNotSupported` is no longer reported. `Deleting` does not exist on a Tenant that has not been deleted.
