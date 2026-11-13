# Tenants

A tenant is one `Tenant` object. Only cluster administrators create them, and the spec is empty: the name is the only
input. Everything else is derived from it (see [names and hostnames](index.md#names-and-hostnames)).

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
and a message that names the failed condition and its reason. `Deleting` appears only after a deletion request; see
[Delete a tenant](#delete-a-tenant).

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
    the boundary run of 2026-11-13 minted each tenant's second client key this way and joined the client with it.

## Delete a tenant

Deleting a Tenant is **not supported**. `kubectl delete tenant alpha` marks the object for deletion, but the
`tenancy.know-me.tools/deletion-guard` finalizer holds it. The operator sets `Deleting=False` with reason
`DeletionNotSupported` and leaves everything in place: the namespace, instance, PVC, Secrets, database, role and address
allocation. The Tenant stays in `Terminating`, and the instance keeps running and keeps serving.

If you must remove a tenant, you do it by hand, and the operator provides no help:

1. Remove the finalizer: `kubectl patch tenant alpha --type=merge -p '{"metadata":{"finalizers":null}}'`.
2. Delete the namespace: `kubectl delete namespace tenant-alpha`. This deletes the PVC holding the noise key.
3. In Postgres, drop database `hs_alpha` and role `hs_alpha` as the admin.

The tenant's address allocation stays in the ledger ConfigMap `tenant-address-ledger`; the operator has no release path
and editing the ledger by hand is unsupported. Recreating a Tenant with the same name afterwards produces a new UID, and
the operator refuses leftover objects it cannot attribute (see [Troubleshooting](troubleshooting.md)).
