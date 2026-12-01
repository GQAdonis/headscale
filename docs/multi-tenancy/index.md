# Multi-tenancy on Kubernetes

The multi-tenant control plane runs many isolated headscale tailnets on one Kubernetes cluster. Each tenant gets its own
headscale instance, its own Postgres database and role, its own address range and its own hostname. A Kubernetes
operator creates and maintains all of it from one small resource, the cluster-scoped `Tenant`.

It lives in this repository in `controlplane/` (its own Go module, the operator) and `deploy/` (Kustomize manifests).
headscale itself is unmodified for this purpose; each tenant runs a headscale image built from this tree.

!!! warning "Early release with deliberate gaps"

    Tenants can be created, suspended and resumed, upgraded (roll forward only) and deleted, with their data kept for a
    grace period and then purged irreversibly. They cannot be backed up or restored through the operator, and there is
    no self-service API. Read [Limitations](limitations.md) before you depend on it.

## Pages

| Page                                                  | Read it to                                                                                      |
| ----------------------------------------------------- | ----------------------------------------------------------------------------------------------- |
| [User manual](manual.md)                              | Learn why it exists and connect devices and endpoints across tenants, start to end              |
| [Install](install.md)                                 | Meet the prerequisites, build the images and apply the manifests                                |
| [Tenants](tenants.md)                                 | Create, suspend, upgrade and delete a tenant, read its status, fetch its keys and join a client |
| [Shared DERP](derp.md)                                | Understand the shared relay, its admission checks and its revocation bound                      |
| [Metrics](metrics.md)                                 | Scrape per-tenant and operator metrics                                                          |
| [Limitations](limitations.md)                         | See what is not supported and which risks are accepted                                          |
| [Troubleshooting](troubleshooting.md)                 | Look up a condition reason or a failing client                                                  |
| [AI agent skills](../ref/integration/agent-skills.md) | Run all of the above through an AI coding agent                                                 |

## Architecture

```text
 tenant clients (tailscale)                       tenant clients (DERP relay)
        |  https://<t>.know-me.tools                     |  https://derp.know-me.tools, 3478/udp
        v                                                v
 +-----------------------------+            +--------------------------------+
 | envoy-gateway-system        |            | controlplane-derp              |
 | Gateway "tenants" (Envoy,   |            | derper (shared, public         |
 | wildcard certificate)       |            | LoadBalancer, own DNS record)  |
 +--------------+--------------+            +---------------+----------------+
                | host-routed, :8080                         | POST /verify, :8081
                v                                            v
 +--------------------------------+   +-----------------------------------------------+
 | tenant-<t> (one per tenant)    |   | controlplane-system                           |
 | headscale (1 pod), PVC for     |<--| operator (2 replicas)                         |
 | the noise key, Service,        |   |  - reconciles Tenants                         |
 | HTTPRoute, default-deny        |   |  - /verify fan-out to every Ready tenant      |
 | NetworkPolicies                |   |  - holds the Postgres admin Secret            |
 +---------------+----------------+   +----------------------+------------------------+
                 | :5432 (tenant role)                        | :5432 (admin role)
                 v                                            v
          +--------------------------------------------------------+
          | Postgres: one server, role and database hs_<t> per tenant |
          +--------------------------------------------------------+
```

- **One headscale per tenant.** Each tenant has its own namespace `tenant-<name>` with one headscale pod (a
  single replica, `Recreate` strategy), a PersistentVolumeClaim for the noise private key and a ClusterIP Service on
  8080 (control protocol and API) and 9090 (metrics). Tenants share no process and no database.
- **The operator** (`controlplane-system/controlplane-operator`, two replicas with leader election) reconciles
  `Tenant` objects. It allocates the tenant's address prefixes, provisions the database, starts the instance, bootstraps
  the admin API key and a first pre-auth key and writes the route. It also serves `POST /verify` for the derper.
- **A shared Gateway** (`envoy-gateway-system/tenants`, Envoy Gateway) terminates TLS for `*.know-me.tools` with one
  wildcard certificate and routes each hostname to the matching tenant. It passes the Tailscale `/ts2021` protocol
  upgrade through.
- **A shared derper** (`controlplane-derp/derper`) is the only DERP relay every tenant uses. It has its own public
  LoadBalancer and DNS name, and it admits a client only after the operator's `/verify` fan-out confirms that some Ready
  tenant knows its node key. See [Shared DERP](derp.md).
- **One shared Postgres** holds every tenant's database. Each tenant gets its own login role with a connection limit, and
  the role can connect only to its own database. The operator holds the admin credentials. See
  [Install](install.md#postgres).

Tenants are isolated from each other by separate processes, databases, address ranges and credentials, and by Kubernetes
NetworkPolicies and admission policies. Isolation has limits, listed on [Limitations](limitations.md).

## Names and hostnames

A tenant's name is its identity. Everything else is derived from it:

| Derived value        | Form                         | Example for `alpha`      |
| -------------------- | ---------------------------- | ------------------------ |
| Namespace            | `tenant-<name>`              | `tenant-alpha`           |
| Postgres role and DB | `hs_<name>`, `-` becomes `_` | `hs_alpha`, `hs_team_a`  |
| Public hostname      | `<name>.know-me.tools`       | `alpha.know-me.tools`    |
| MagicDNS base domain | `<name>.ts.know-me.tools`    | `alpha.ts.know-me.tools` |

The name must be a lowercase DNS label of at most 40 characters (`a-z`, `0-9`, `-`; no leading or trailing hyphen).
Admission rejects other names. These names are reserved and rejected: `derp`, `api`, `ts`, `www`, `auth`, `admin`,
`controlplane`. `derp` is reserved because `derp.know-me.tools` is the shared relay, and `ts` because tenant MagicDNS
domains live under `ts.know-me.tools`.

Each tenant also receives an IPv4 `/22` inside `100.64.0.0/10` and an IPv6 `/64` inside `fd7a:115c:a1e0::/48`. The
prefixes are disjoint between tenants, so the pool holds roughly four thousand tenants. A `/22` allows about a thousand
nodes per tenant. The slot sizes cannot change once a tenant exists.

### Changing the base domain

`know-me.tools` is the default base domain. To serve another domain, start the operator with `--base-domain=<domain>`
(and `--derp-hostname` if the relay is not `derp.<domain>`) and patch every line marked `# base-domain` in the gateway
and derper components. [Install](install.md#changing-the-base-domain) lists the patches. Hostnames of existing tenants
change when the base domain changes, so choose it before you create tenants.

## What the operator creates for a tenant

In `tenant-<name>`: ConfigMap `headscale-config`, PVC `headscale-data`, Deployment and Service `headscale`, HTTPRoute
`headscale`, three allow NetworkPolicies next to a default-deny policy, RoleBinding `controlplane-operator`, and Secrets
`headscale-db`, `headscale-admin` and `tenant-preauth`. Every object carries the label
`tenancy.know-me.tools/tenant=<name>`. In Postgres: role and database `hs_<name>`. In `controlplane-system`: an entry in
the address ledger ConfigMap `tenant-address-ledger`.
