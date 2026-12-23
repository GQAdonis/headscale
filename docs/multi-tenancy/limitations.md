# Limitations

This page lists what the multi-tenant control plane does not do, the risks that were reviewed and accepted, and the
smaller known gaps. It describes the code and manifests in this repository.

## Not supported

### Tenant lifecycle

| Operation          | Status        | What to expect                                                                                          |
| ------------------ | ------------- | ------------------------------------------------------------------------------------------------------- |
| Create             | Supported     | See [Tenants](tenants.md).                                                                              |
| Delete             | Supported     | Quiesced at once, data kept for `--deletion-grace-period`, then purged irreversibly. See below.        |
| Suspend and resume | Supported     | Scales the instance to 0 and denies new relay admissions. It is not a data-plane cutoff. See below.    |
| Upgrade            | Supported, roll forward only | Per-tenant, digest-pinned image through `spec.headscaleImage`, from an allowed repository. No canary or ordering, and no rollback after migrations. |
| Backup and restore | Not supported | The operator takes and tests no backups. A tenant's state is its database `hs_<name>` plus the PVC `headscale-data` (the noise key); a consistent backup needs both, made with your own tooling. There is no restore from the data a deleted tenant retains during its grace period. |

**Deleting a Tenant.** `kubectl delete tenant <name>` stops the tenant at once: the route is removed, the instance is
scaled to 0, the database role is set to `NOLOGIN` and the relay denies its nodes. `Deleting` is `True` with reason
`GracePeriod`, and the namespace, PVC, Secrets, database, role and address prefixes are kept until `status.purgeAfter`,
which is never earlier than the deletion time plus `--deletion-grace-period` (default `168h`). After that the operator
drops the database and role, deletes the namespace and releases the prefixes into quarantine, in that order, and removes
the finalizer. The purge is irreversible and a deletion cannot be cancelled. `DeletionNotSupported` is no longer
reported. Objects the Tenant does not own are skipped, not deleted. The procedure, the purge order and the emergency
path (removing the finalizer by hand, which skips the purge and does not quarantine the prefixes) are in
[Tenants](tenants.md#delete-a-tenant).

**Suspending a Tenant.** `spec.suspend: true` scales the instance to 0 and denies the tenant's nodes new admissions on
the shared relay. Everything else is kept, and credentials stay valid. Nodes that already hold a relay session, or that
reach each other directly, keep their connectivity (accepted risk A13). See [Tenants](tenants.md#suspend-and-resume).

**Upgrading a Tenant.** Headscale database migrations only move forward. Rolling a tenant back to an older image after
the newer one has migrated its database is not blocked and is unsupported, and the operator takes no backup first. A
change to the operator-wide `--headscale-image` restarts every tenant that has no `spec.headscaleImage`. See
[Tenants](tenants.md#upgrade-a-tenants-headscale).

### Address pool and quarantine

A purged tenant's IPv4 `/22` and IPv6 `/64` are held out of the pool for `--prefix-quarantine` (default `720h`), counted
from the moment they are released at the end of the purge, so that old addresses are not handed to a new tenant at once.
The IPv4 pool `100.64.0.0/10` holds 4096 `/22` slots, a few less after the ranges headscale never assigns, so about
4000. The usable pool is:

```text
about 4000 - tenants that exist (including those in their grace period)
           - tenants purged within the last --prefix-quarantine window
```

With the defaults, a deleted tenant's slot is unavailable for the grace period plus the quarantine, 37 days. An
installation that deletes 100 tenants a month has about 100 slots tied up in quarantine at any time. The IPv6 pool has
65536 slots and is not the limit. When no slot is free, new tenants report `PoolExhausted`.

`--prefix-quarantine=0` makes released prefixes reusable at once. It is unsafe outside tests: logs, allowlists and
firewall rules that still name the old addresses would then attribute or admit the new tenant (accepted risk below,
L9 of the threat model).

### Product surface

- **No self-service API.** Only cluster administrators create Tenants. `Tenant.spec` has four optional fields,
  `suspend`, `headscaleImage`, `signIn` and `access`, so there is no other per-tenant configuration through Kubernetes. Within a tenant, headscale's own API (with the tenant's admin key) manages
  users, nodes and policy.
- **No automatic image or key lifecycle beyond what [Tenants](tenants.md#keys-and-secrets) describes.** Admin keys are
  replaced when the instance rejects them; they are not rotated on a schedule. Images change only when an administrator
  changes them.
- **One replica per tenant.** Each tenant's headscale runs as a single pod with the `Recreate` strategy, so a restart
  interrupts that tenant's control plane while the pod is replaced. The shared derper also runs one
  replica. The operator runs two.
- **Capacity.** The default pools give roughly four thousand tenants at a time (IPv4 `/22` slots in `100.64.0.0/10`,
  reduced by quarantine, see [above](#address-pool-and-quarantine)), each with about a thousand nodes. The Postgres connection budget is usually the first limit; see
  [sizing](install.md#sizing).
- **headscale from this tree.** Released headscale images up to 0.29.x do not work with the operator. You build the image
  yourself.
- **One base domain per installation**, chosen before you create tenants.

### Verification status

- Production DNS-01 issuance was not exercised. `gateway-issuer-prod` is an unvalidated template; the DNS provider and its
  credentials are not named in this repository.
- The previous phase's end-to-end run `20261113T080854Z` (2026-11-13, `controlplane/hack/e2e/run.sh`) passed 19 checks
  (SC-1 to SC-11, SEC-1 to SEC-8) and the `/ts2021` spike, on k3s 1.35 with cert-manager v1.21.3 and Envoy Gateway v1.9.3.
  It exercised the client join, `/ts2021` through Envoy, the admin and pre-auth key flows, NetworkPolicy enforcement,
  the admission policies, the `/verify` flood bounds and the Postgres connection limits described here.
- The run `20261114T204003Z` (2026-11-14) supersedes it: 36 of 36 scenarios passed (SC-1 to SC-11, SEC-1 to SEC-15,
  LC-1 to LC-9 and REG-1), on Kubernetes 1.35 on k3d 5.9.0 with cert-manager v1.21.3 and Envoy Gateway v1.9.3, two
  operator replicas, `--deletion-grace-period=90s` and `--prefix-quarantine=720h`. It covers the lifecycle:
  delete, grace period and purge (LC-1, LC-2, LC-9), prefix quarantine (LC-3), suspend and resume (LC-4), per-tenant
  upgrade (LC-5), purge with Postgres unreachable, leader loss mid-purge and a malformed ledger (LC-6, LC-7, LC-8),
  confinement of the operator's namespace delete (SEC-9, SEC-13) and purge tamper resistance (SEC-10 to SEC-15). It did
  not test the default `168h` grace period, a rollback to an older image, backup or restore, or production DNS-01
  issuance.
- Relay denies are decided per operator replica. The derper's `/verify` client keeps a single connection, so a given
  relay check may be answered by one replica, and the deny reasons `tenant_deleting` and `tenant_suspended` are known only
  to a replica that had admitted the node key earlier. The run recorded the answering replica and counted the reason per
  replica; it did not show that every replica attributes a deny.
- The derper runs without `-accept-connection-limit`/`-accept-connection-burst`: at the pinned tailscale version
  they make the derper exit when the limit trips (observed in SEC-6 of an earlier boundary run, on 2026-11-12).

## Isolation limits

Isolation between tenants is separate processes, databases, address pools and credentials, enforced by NetworkPolicy and
admission policy. It is not a hard multi-cluster boundary. These properties bound what it can promise:

- **NetworkPolicy must be enforced.** If your CNI does not enforce it, tenants can reach each other's pods. The
  e2e harness checks enforcement (SEC-1) on its own cluster; check yours.
- **The operator is powerful.** It holds a Postgres superuser, can create namespaces and RoleBindings, and has
  `pods/exec`, `secrets` and Deployment write access in tenant namespaces. These are granted **only inside tenant
  namespaces** (a ClusterRole bound by a per-tenant RoleBinding), not cluster-wide. Admission policies confine its
  namespace writes to `tenant-*`, require Pod Security `restricted` there, limit its RoleBindings to its own tenant
  namespaces and ServiceAccount, and block tenant namespaces from creating non-ClusterIP Services. Its cluster-wide
  permissions are still read access to Deployments, NetworkPolicies, HTTPRoutes and namespaces, plus namespace create,
  patch and **delete**. RBAC cannot scope a delete by name prefix, so the delete is confined by the admission policy
  `tenant-namespace-identity`: the operator may delete only a namespace named `tenant-<name>` that carries the tenant
  label and a tenant-uid annotation. The operator checks that policy and its binding before every namespace delete and
  refuses to purge without them (`PurgeFailed`). It can also drop Postgres databases and roles as the admin, guarded by
  the ownership stamps. A compromised operator can read every tenant's keys and database credentials and can destroy
  tenant data.
- **The shared Gateway is one trust domain.** All tenants share one Envoy fleet and one wildcard certificate. A
  compromise of the Gateway affects every tenant.

## Accepted risks

These were reviewed and accepted for this release.

| ID  | Risk                                                                                                                               |
| --- | ---------------------------------------------------------------------------------------------------------------------------------- |
| A1  | The operator can `pods/exec` into pods in tenant namespaces (it bootstraps the admin key that way). Accepted because the grant is confined to tenant namespaces. |
| A2  | A compromised tenant instance can answer "admit" for any key and so open the shared relay. Mitigated by per-tenant admit metrics and logs. A tenant's `spec.headscaleImage` runs code in that tenant's trust domain, so it is limited to the repositories in `--allowed-image-repositories`. |
| A3  | One tenant's node can learn whether another tenant's node key is connected to the shared relay. No payload is exposed.            |
| A4  | A removed node keeps an established DERP session, and can reconnect for up to the cache TTL. See [Shared DERP](derp.md#revocation-bound). Extended: the same holds for the nodes of a suspended tenant and of a deleted tenant, during its grace period and after the purge, until each session disconnects. New admissions are denied from the moment of the request. |
| A5  | In-cluster traffic to tenants (admin Bearer key, `/verify`) is plain HTTP; NetworkPolicy is the authentication. This depends on enforcement. |
| A6  | The admin key lasts 90 days with no schedule. It is replaced when the instance rejects it, and the old key is expired then.       |
| A7  | A live single-use pre-auth key always exists until first use (re-minted every 24 hours if unused).                                 |
| A8  | The operator holds a Postgres superuser.                                                                                           |
| A9  | Every tenant hostname publicly serves `/verify`, `/api/v1` and the API documentation, as headscale does. API calls need a key.    |
| A10 | All tenants share one wildcard certificate and one Envoy fleet.                                                                    |
| A11 | Data remanence after a purge. `DROP DATABASE` does not erase it from the Postgres write-ahead log, from backups or point-in-time recovery archives you keep, or from the storage that held it. Deleting the namespace deletes the PVC, but a PersistentVolume with reclaim policy `Retain` stays, and with it the tenant's noise key. The grace period keeps all data live and recoverable by an administrator. |
| A12 | The address ledger is an unauthenticated ConfigMap (`tenant-address-ledger`). Anyone who can write ConfigMaps in `controlplane-system` can delete a quarantine record and free its slot early, or add one to withhold a slot. A malformed entry makes every allocation and release fail closed, so purges stall rather than release wrongly. The operator treats a `releasedAt` more than five minutes in the future as corruption, and holds a purge when the ledger is missing while the Tenant's status lists prefixes. Accepted on the condition that write access to that namespace stays with cluster administrators (finding M7). |
| A13 | Suspend is not a data-plane cutoff. A suspended tenant's established DERP sessions and direct peer-to-peer WireGuard paths keep working, its credentials stay valid, and its database role keeps `LOGIN`. Suspend stops the control plane and new relay admissions only. |

## Known gaps

Smaller findings that remain documented rather than fixed:

- **Postgres TLS** is not verified with `sslmode=require`, and the dev setup uses `disable` (see [Install](install.md#postgres)).
- **Shared catalogs.** A tenant role can read the names of roles and databases from inside its own database; it cannot
  connect to other databases.
- **Images** are built from base images referenced by tag, not digest (`golang`, distroless). The operator image
  reference in the base is `headscale-controlplane:dev` until you pin it. The derper is built from a `tailscale.com`
  pseudo-version. Pin your own built images by digest.
- **Debug endpoints.** `/debug/statsviz` on a tenant's port 9090 also admits private (RFC 1918) sources; it exposes
  runtime statistics only. Do not give the `metrics-scraper` label to namespaces you do not trust. If your pod or node CIDR
  lies in `100.64.0.0/10`, the CGNAT-based debug gate is weaker.
- **Operator probes** on `:8082` are open to all pods; metrics on `:8080` are restricted to `metrics-scraper` namespaces.
- **NAT and the per-source limit.** Large sites behind one address reconnect slowly after a derper restart; see
  [Shared DERP](derp.md#bounds-and-rate-limits).
- **Deployment environment variables.** The operator can read Deployments cluster-wide, so credentials written inline in
  any Deployment's `env` are readable by it. Keep credentials in Secrets.
- **External Postgres** is unsupported outside the cluster for tenant pods; the operator egress needs an overlay patch
  ([Install](install.md#external-postgres)).
- **Gateway timeouts.** The route request timeout is disabled gateway-wide (needed for the `/ts2021` upgrade). A stream
  idle timeout of 15 minutes bounds idle streams.
- **Reserved names.** Only seven names are reserved; this is acceptable while only administrators create Tenants.
- **No early purge and no shortening of the grace period.** The purge waits for `status.purgeAfter`. The only way to end a
  deletion sooner is to remove the finalizer by hand, which skips the purge ([Tenants](tenants.md#emergency-finalizer-removal)).
- **The namespace delete cascades.** Objects an administrator added to `tenant-<name>` are deleted with it, and a
  PersistentVolume with reclaim policy `Retain` outlives its claim.
- **Upgrade of older installs.** Tenants provisioned by an operator that did not stamp ownership need a one-time manual
  annotation or database comment ([Install](install.md#upgrading-an-existing-install)).
