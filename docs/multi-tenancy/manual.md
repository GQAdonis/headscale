# User manual

This manual explains what the multi-tenant control plane adds to headscale, why it matters, and how to use it to connect
many devices and services across many separate tailnets. It is the guided path; the other pages in this section are the
reference.

Examples use the base domain `prometheusags.ai`, the one the production install on the `ssr` cluster serves. The
shipped default is `know-me.tools`; substitute your own.

| If you are                                    | Read                                                                       |
| --------------------------------------------- | -------------------------------------------------------------------------- |
| Deciding whether this fits                    | [What changed and why](#what-changed-and-why)                              |
| A cluster administrator setting up a customer | [Create a tenant](#create-a-tenant), [Operate a tenant](#operate-a-tenant) |
| Connecting laptops, servers and phones        | [Connect devices](#connect-devices)                                        |
| Reaching machines that cannot run Tailscale   | [Reach endpoints behind a device](#reach-endpoints-behind-a-device)        |
| Running the production install                | [The production install](#the-production-install)                          |

## What changed and why

Stock headscale is one control server for one organisation. Every user and every device lives in the same database and
the same address range, and one access policy covers all of them. Serving a second, unrelated organisation meant
installing a second headscale by hand: another database, another hostname, another certificate, another relay.

The control plane in `controlplane/` and `deploy/` turns that into one small Kubernetes object. You apply a `Tenant`
and an operator builds a complete, separate tailnet for it.

| Change                   | What you get                                                       | Why it matters                                                                                     |
| ------------------------ | ------------------------------------------------------------------ | -------------------------------------------------------------------------------------------------- |
| One headscale per tenant | A dedicated headscale pod, namespace, database, role and noise key | Tenants share no process and no data. A fault or a compromise in one does not expose another.      |
| Disjoint address ranges  | Each tenant gets its own IPv4 `/22` and IPv6 `/64`                 | Addresses never collide between tenants, so logs, firewall rules and allowlists stay unambiguous.  |
| One hostname per tenant  | `https://<tenant>.<base-domain>` behind a shared Gateway           | One wildcard DNS record and one certificate serve every tenant. Adding a tenant needs no DNS work. |
| Automatic bootstrap      | An admin API key and a first pre-auth key, stored in Secrets       | A new tenant is usable minutes after `kubectl apply`, with no manual key ceremony.                 |
| One shared relay         | A single DERP relay that admits only nodes some tenant knows       | Devices behind strict NAT still connect, without running a relay per tenant or an open relay.      |
| A full lifecycle         | Suspend, resume, per-tenant upgrade, delete with a grace period    | You can pause a customer, stage an upgrade on one tenant, and remove a tenant without orphans.     |
| Guard rails              | Default-deny NetworkPolicies, admission policies, ownership stamps | The operator can only touch tenant namespaces, and a purge only destroys what the tenant owns.     |

Headscale itself is not forked for this. Each tenant runs a headscale image built from this repository, because released
images up to 0.29.x do not serve the HTTP API the operator calls.

### What it does not change

- A device belongs to **one tailnet at a time**. Tenants are separate tailnets, and nothing routes between them.
- Devices still talk to each other directly with WireGuard whenever they can. The relay carries traffic only when a
  direct path cannot be made.
- There is no self-service. Only a cluster administrator creates, suspends or deletes a `Tenant`.

Read [Limitations](limitations.md) before you depend on it. It lists what is unsupported and which risks were accepted.

## How the pieces fit

```text
 device (tailscale)                                device (tailscale, no direct path)
        |  https://<tenant>.prometheusags.ai              |  https://derp.prometheusags.ai, 3478/udp
        v                                                 v
 shared Envoy Gateway (wildcard certificate)       shared derper (own LoadBalancer)
        |  routed by hostname                             |  "do you know this node key?"
        v                                                 v
 tenant-<name>: one headscale pod  <---------------  operator (2 replicas)
        |                                                 |
        v                                                 v
 Postgres: one database and role per tenant, hs_<name>
```

Two public addresses exist for the whole installation:

| DNS record                                   | Points to                     | Carries                                                    |
| -------------------------------------------- | ----------------------------- | ---------------------------------------------------------- |
| `*.<base-domain>` (or one record per tenant) | The shared Gateway's address  | Registration, map updates and the tenant's API, on 443/tcp |
| `derp.<base-domain>`                         | The derper's own LoadBalancer | Relayed traffic on 443/tcp and 80/tcp, STUN on 3478/udp    |

The two must not be the same address. A `derp` record that resolves to the Gateway breaks relaying.

A tenant's name is its identity. Everything else is derived from it:

| Derived value        | Form                      | Example for `test`         |
| -------------------- | ------------------------- | -------------------------- |
| Namespace            | `tenant-<name>`           | `tenant-test`              |
| Public hostname      | `<name>.<base-domain>`    | `test.prometheusags.ai`    |
| MagicDNS base domain | `<name>.ts.<base-domain>` | `test.ts.prometheusags.ai` |
| Database and role    | `hs_<name>`               | `hs_test`                  |

Names are lowercase DNS labels of at most 40 characters. `derp`, `api`, `ts`, `www`, `auth`, `admin` and `controlplane`
are reserved. See [names and hostnames](index.md#names-and-hostnames).

## Create a tenant

You need cluster-administrator access to the cluster that runs the operator.

1. Make sure the tenant's hostname resolves to the shared Gateway. With a wildcard record this is already true. Without
   one, add a record for `<name>.<base-domain>`.

1. Apply the object. The name is the only required input:

    ```yaml title="acme.yaml"
    apiVersion: tenancy.know-me.tools/v1alpha1
    kind: Tenant
    metadata:
      name: acme
    ```

    ```sh
    kubectl apply -f acme.yaml
    kubectl wait --for=condition=Ready tenant/acme --timeout=10m
    kubectl get tenants
    ```

1. Confirm the tenant answers from outside the cluster:

    ```sh
    curl -sS -o /dev/null -w '%{http_code}\n' https://acme.prometheusags.ai/health
    ```

    `200` means the Gateway routes the hostname to the tenant's headscale.

The operator works through seven stages (namespace, addresses, database, instance, route, admin key, pre-auth key). If
`Ready` stays `False`, its message names the stage that failed; look the reason up on
[Troubleshooting](troubleshooting.md).

Several tenants can be applied together. They are provisioned two at a time and receive disjoint address ranges.

## Connect devices

Every device needs the tenant's login server URL and a pre-auth key.

### Get a key for the first device

The operator stores one single-use pre-auth key in Secret `tenant-preauth`. Write it to a private file; do not print it:

```sh
umask 077
kubectl -n tenant-acme get secret tenant-preauth -o jsonpath='{.data.preauth-key}' | base64 -d > preauth.key
```

The Secret has two fields, `login-server` and `preauth-key`. Read `preauth-key` by name as above.

!!! warning "The stored key works once"

    After the first device joins, `tenant-preauth` still holds that key, now used. The operator does not replace a used
    key. Every further device needs a key you mint yourself (next section). An unused key expires after 24 hours and is
    then replaced.

### Mint keys for more devices

Use the tenant's own API with its admin key. The tenant user is named like the tenant.

```sh
t=acme
host="https://$t.prometheusags.ai"
admin=$(kubectl -n "tenant-$t" get secret headscale-admin -o jsonpath='{.data.api-key}' | base64 -d)

# 1. the tenant user's id
printf 'header = "Authorization: Bearer %s"\n' "$admin" \
  | curl -sS -K - "$host/api/v1/user?name=$t"

# 2. one key per device, valid for two hours
uid=<id from step 1>
exp=$(date -u -v+2H +%Y-%m-%dT%H:%M:%SZ)     # macOS; GNU date: date -u -d '+2 hours' +%Y-%m-%dT%H:%M:%SZ
body=$(printf '{"user":"%s","reusable":false,"ephemeral":false,"expiration":"%s"}' "$uid" "$exp")
printf 'header = "Authorization: Bearer %s"\nheader = "Content-Type: application/json"\n' "$admin" \
  | curl -sS -K - -X POST -d "$body" "$host/api/v1/preauthkey" \
  | jq -r .preAuthKey.key > device2.key
unset admin
```

Choose the key type to suit the rollout:

| You are joining                       | Set                 | Note                                                                     |
| ------------------------------------- | ------------------- | ------------------------------------------------------------------------ |
| One device                            | `"reusable": false` | The key is spent on first use. Safest to hand to another person.         |
| A fleet from one script or image      | `"reusable": true`  | Anyone who holds the key can join until it expires. Keep it short-lived. |
| Short-lived workloads (CI jobs, pods) | `"ephemeral": true` | The node is removed after it goes offline.                               |

A cluster administrator can also mint a key inside the tenant's pod, without the API:

```sh
kubectl -n tenant-acme exec deploy/headscale -- \
  headscale preauthkeys create --user 1 --expiration 1h -o json | jq -r .key > device2.key
```

`--user` takes the tenant user's id, which is `1` on a tenant that has only the user the operator created.

### Join a device

Install a Tailscale client, version 1.84.0 or later, then register it against the tenant's hostname. Pass the key as a
file so it does not appear in the process list:

```sh
sudo tailscale up --login-server "https://acme.prometheusags.ai" --auth-key "file:$PWD/preauth.key" --hostname laptop-1
```

Repeat on each device with its own key and hostname. Delete the key files afterwards.

| Platform         | How to point the client at the tenant                                                                                       |
| ---------------- | --------------------------------------------------------------------------------------------------------------------------- |
| Linux, macOS CLI | `tailscale up --login-server https://<tenant>.<base-domain> --auth-key file:<path>`                                         |
| Windows          | The same command in an elevated prompt                                                                                      |
| iOS and Android  | Set the alternate server URL in the app. See [Apple](../usage/connect/apple.md) and [Android](../usage/connect/android.md). |

On macOS with the Homebrew `tailscale` formula, the daemon must be running first
(`sudo brew services start tailscale`).

!!! note "After `tailscale down`"

    Bringing the client back with `tailscale up` requires the same `--login-server` again. Without it the client refuses
    to change servers and stays stopped.

### Check that it works

On each device:

```sh
tailscale status          # this device and its peers, with their tailnet addresses
tailscale ip -4           # this device's IPv4 address inside the tenant's /22
tailscale netcheck        # the preferred relay should be "know-me"
tailscale ping laptop-2   # reports "via DERP(know-me)" or a direct address
```

From the administrator's side, list the tenant's nodes:

```sh
printf 'header = "Authorization: Bearer %s"\n' "$admin" | curl -sS -K - "$host/api/v1/node" | jq '.nodes[] | {id, name, ipAddresses, online}'
```

### Reach one device from another

Every device gets an IPv4 address from the tenant's `/22`, an IPv6 address from its `/64`, and a MagicDNS name
`<hostname>.<tenant>.ts.<base-domain>`. Any of them works as a destination:

```sh
ssh user@laptop-2                                   # short name, through MagicDNS
curl http://server-1.acme.ts.prometheusags.ai:8080  # full MagicDNS name
ping 100.64.0.2                                     # tailnet IPv4 address
```

MagicDNS names resolve to the IPv4 address, so connecting by name uses IPv4. Nothing needs to be configured for that.

!!! warning "Every device in a tenant can reach every other device in it"

    A tenant's headscale is rendered with `policy.mode: file` and no policy file, which headscale treats as allow-all.
    Because the mode is `file`, the policy cannot be set through the API either; `PUT /api/v1/policy` is refused. Until
    per-tenant policy is added, separate groups that must not reach each other by putting them in **different tenants**.

!!! note "DNS on joined devices"

    Each tenant sets `override_local_dns: true` with Cloudflare resolvers (`1.1.1.1`, `1.0.0.1` and their IPv6
    addresses). A joined device sends its ordinary DNS queries to those resolvers while Tailscale is up. Run the client
    with `--accept-dns=false` to keep the device's own resolver; MagicDNS names then stop resolving on that device.

## Reach endpoints behind a device

Some endpoints cannot run a Tailscale client: a printer, a database appliance, a whole office or cloud subnet. One
joined device can route to them on behalf of the tailnet. It is called a subnet router.

1. On the device that can reach the endpoints (Linux, with IP forwarding enabled), advertise their network:

    ```sh
    sudo tailscale set --advertise-routes=10.20.0.0/24
    ```

1. Approve the route. A tenant has no auto-approval rules, so an administrator approves each route through the API.
   The call **sets** the approved list, so include every route the node should serve:

    ```sh
    node=<id from GET /api/v1/node>
    printf 'header = "Authorization: Bearer %s"\nheader = "Content-Type: application/json"\n' "$admin" \
      | curl -sS -K - -X POST -d '{"routes":["10.20.0.0/24"]}' "$host/api/v1/node/$node/approve_routes"
    ```

1. On the devices that should use the route, accept it. Linux clients do not accept routes by default:

    ```sh
    sudo tailscale set --accept-routes
    ```

Those devices now reach `10.20.0.0/24` through the subnet router. Pick subnets that do not overlap the tenant's own
`/22` or the networks the client devices already sit on. An exit node works the same way: advertise with
`--advertise-exit-node`, then approve `0.0.0.0/0` and `::/0` for that node. See [Routes](../ref/routes.md).

## Many tenants, many devices

The pattern for connecting several groups of devices is one tenant per group that must stay separate.

```text
 tenant "acme"   (100.64.0.0/22)          tenant "globex"  (100.64.4.0/22)
   laptop-1  <-->  server-1                 laptop-9  <-->  nas-1
   laptop-2  <-->  subnet router            phone-3   <-->  ci-runner (ephemeral)
        \            |                            (no path between the two tenants)
         \--> 10.20.0.0/24 (office LAN)
```

| Goal                                                | Do this                                                                                                                                                                                   |
| --------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Connect several devices to each other               | Join them all to one tenant. They reach each other at once.                                                                                                                               |
| Keep two customers or environments apart            | Give each its own tenant. Their devices cannot see or reach each other.                                                                                                                   |
| Give one tenant access to machines without a client | Add a subnet router in that tenant and approve its routes.                                                                                                                                |
| Use one laptop with two tenants                     | Add a second profile: `tailscale login --login-server https://<other>.<base-domain> --auth-key file:<key>`, then move between them with `tailscale switch`. Only one is active at a time. |
| Hand a customer control of their own devices        | Give them their tenant's admin key and hostname. It manages only that tenant.                                                                                                             |

Capacity: about four thousand tenants per installation and about a thousand devices per tenant. The Postgres
connection budget is usually the first limit; see [sizing](install.md#sizing).

## Operate a tenant

All of these are changes to the `Tenant` object. Each is described fully on [Tenants](tenants.md).

### Remove or expire one device

```sh
printf 'header = "Authorization: Bearer %s"\n' "$admin" | curl -sS -K - -X DELETE "$host/api/v1/node/$node"
```

Deleting a node revokes it. Expiring it (`POST /api/v1/node/$node/expire`) forces it to log in again but does **not**
remove its relay access. A removed device keeps a relay session it already holds until that session ends; see the
[revocation bound](derp.md#revocation-bound).

### Suspend and resume

```sh
kubectl patch tenant acme --type=merge -p '{"spec":{"suspend":true}}'     # stop
kubectl patch tenant acme --type=merge -p '{"spec":{"suspend":false}}'    # start again
```

Suspending scales the tenant's headscale to zero and denies its devices new relay admissions. Nothing is deleted, and
on resume devices come back with the same identities and addresses. It is **not** a data-plane cutoff: devices that
already reach each other directly keep doing so.

### Upgrade one tenant

```sh
kubectl patch tenant acme --type=merge \
  -p '{"spec":{"headscaleImage":"<repository>@sha256:<64 lowercase hex>"}}'
```

The image must be pinned by digest and come from an allowed repository. Only that tenant restarts. Tenants without an
override follow the operator's image, so changing the operator's image restarts all of them at once; set the override
on one tenant first to stage a rollout. Upgrades roll forward only, and the operator takes no backup first.

### Delete

```sh
kubectl delete tenant acme --wait=false
kubectl get tenant acme -o jsonpath='{.status.purgeAfter}{"\n"}'
```

The tenant stops within seconds: its route is removed, its headscale is scaled to zero, its database role can no longer
log in, and the relay denies its devices. Its data is kept until `status.purgeAfter` (seven days by default), then the
database, the namespace and the address ranges are released, in that order. The purge is irreversible, the deletion
cannot be cancelled, and the grace period can be extended but never shortened. The freed address ranges are held back
for another thirty days before reuse.

### Back up

The operator takes no backups. A tenant's state is its database `hs_<name>` plus the PVC `headscale-data`, which holds
the noise key. A usable backup needs both, taken with your own tooling.

## The production install

The `ssr` AKS cluster runs the control plane from `deploy/overlays/ssr`.

| Item             | Value                                                                                        |
| ---------------- | -------------------------------------------------------------------------------------------- |
| Base domain      | `prometheusags.ai`                                                                           |
| Tenant hostnames | `https://<tenant>.prometheusags.ai`, on the cluster's existing shared Envoy Gateway          |
| Gateway listener | `https-headscale` on `envoy-gateway-system/acme-http01-gateway`                              |
| Relay            | `derp.prometheusags.ai`, region `900` (`know-me`), its own LoadBalancer                      |
| Certificate      | The existing wildcard Secret `prometheusags-ai-wildcard-tls`, renewed by hand                |
| Postgres         | One in-cluster StatefulSet on a retained 20Gi volume. No backups are configured.             |
| Images           | `sansabaacr.azurecr.io/headscale-controlplane/{operator,headscale,derper}`, pinned by digest |

### Deploying

The workflow `.github/workflows/deploy-ssr.yml` runs on every push to `main` that touches `controlplane/`, `deploy/`,
`gen/client/v1/` or the workflow file itself, and can be started by hand. An upstream sync usually regenerates
`gen/client/v1/`, so merging one deploys. It builds the three images, pushes them, applies the overlay with each
image pinned to the digest it just pushed, copies the wildcard certificate to the derper, adds the one tenant listener
to the shared Gateway, and waits for the rollouts. Its summary reports the two public addresses to put in DNS.

!!! warning "Every deploy restarts tenants"

    Each run builds a new headscale image, and a new digest changes the operator's `--headscale-image`. Every tenant
    without its own `spec.headscaleImage` restarts on that deploy, all at once. Pin a tenant with `spec.headscaleImage`
    to keep it on a known build.

### Things to know about this install

- **Certificate renewal is manual twice over.** The wildcard certificate is renewed by hand, and the derper loads its
  copy only at start. After a renewal, run the deploy workflow (it re-copies the Secret) and restart the derper:
  `kubectl -n controlplane-derp rollout restart deployment/derper`. That drops every relay session; devices reconnect.
- **Some tenant names are unreachable.** Other applications have their own listeners on the same Gateway for specific
  hostnames under `prometheusags.ai`. A tenant named like one of them would never receive traffic. At the time of
  writing those are `auth-ssr`, `bossfang`, `forge-ssr`, `gate-ssr`, `report-spec`, `ssr`, `uar` and `workspace-ssr`.
  The list changes with the cluster, so check the Gateway's listeners before choosing a name:
  `kubectl -n envoy-gateway-system get gateway acme-http01-gateway -o jsonpath='{range .spec.listeners[*]}{.hostname}{"\n"}{end}'`
- **The relay is IPv4 only.** `derp.prometheusags.ai` has no AAAA record.

## Administer with an AI agent

The fork ships [agent skills](../ref/integration/agent-skills.md) that let an AI coding agent do everything in this
manual: create a tenant, join devices, mint keys, suspend, upgrade and delete tenants, and diagnose failures. Install
them in Claude Code with:

```sh
claude plugin marketplace add GQAdonis/headscale
claude plugin install headscale-tenancy@headscale
claude plugin install headscale-admin@headscale
```

Then ask in plain language, for example "create a tenant called acme and join this laptop to it". The skills keep keys
out of the conversation, and every destructive step asks for your confirmation. They act with your `kubectl` access, so
review what the agent proposes before approving it.

## What has been verified

| Claim                                                                                    | Evidence                                                                                                                    |
| ---------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------- |
| Create, join, key minting, isolation between tenants, suspend, upgrade, delete and purge | End-to-end run `20261114T204003Z` on a local k3d cluster, 36 of 36 scenarios                                                |
| The production install serves a tenant                                                   | Tenant `test` is Ready on `ssr`; `/health` returns 200 and the `/ts2021` upgrade returns 101                                |
| The production relay answers and admits only known nodes                                 | HTTPS 200, STUN replies, a registered key admitted and an unregistered key refused                                          |
| One device joins the production tenant                                                   | A macOS client joined `test`, received an address in `100.64.0.0/22` and uses relay `know-me`                               |
| A deploy after an upstream sync keeps tenants working                                    | After the sync to upstream `93e49a03` deployed (2026-12-01), `test` was Ready on the new image and the device stayed online |
| The agent skills' scripts and MCP server work against the production tenant              | Read-only: tenant status, users and nodes listed, server errors parsed, no key in any output                                |

Not yet exercised on the production install:

- Traffic between two devices, direct or relayed. Only one device has joined.
- Subnet routes, exit nodes, reusable and ephemeral keys, and switching one client between two tenants. The commands in
  this manual for those come from headscale's API and the Tailscale client, not from a recorded run here.
- Suspend, upgrade and delete of a production tenant.
- IPv6 between devices. A device connecting to its own tailnet IPv6 address over TCP timed out in testing; the cause is
  not known, and IPv4 was unaffected.

## Where to go next

| Topic                                                   | Page                                                  |
| ------------------------------------------------------- | ----------------------------------------------------- |
| Prerequisites, images, flags and applying the manifests | [Install](install.md)                                 |
| Every status field, condition and lifecycle rule        | [Tenants](tenants.md)                                 |
| Relay admission, rate limits and the revocation bound   | [Shared DERP](derp.md)                                |
| Scraping per-tenant and operator metrics                | [Metrics](metrics.md)                                 |
| Unsupported operations and accepted risks               | [Limitations](limitations.md)                         |
| Condition reasons and failing clients                   | [Troubleshooting](troubleshooting.md)                 |
| The tenant's HTTP API                                   | [API reference](../ref/api.md)                        |
| Doing all of this through an AI agent                   | [AI agent skills](../ref/integration/agent-skills.md) |
