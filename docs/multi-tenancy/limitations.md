# Limitations

This page lists what the multi-tenant control plane does not do, the risks that were reviewed and accepted, and the
smaller known gaps. It describes the code and manifests in this repository.

## Not supported

### Tenant lifecycle

| Operation          | Status        | What to expect                                                                                          |
| ------------------ | ------------- | ------------------------------------------------------------------------------------------------------- |
| Create             | Supported     | See [Tenants](tenants.md).                                                                              |
| Upgrade            | Not supported | There is no upgrade procedure. The headscale image is one operator-wide setting, not per tenant. Changing it is neither staged nor tested, and the operator offers no canary, ordering or rollback. |
| Backup and restore | Not supported | The operator takes and tests no backups. A tenant's state is its database `hs_<name>` plus the PVC `headscale-data` (the noise key); a consistent backup needs both, made with your own tooling. |
| Suspend            | Not supported | There is no way to stop a tenant through the operator. Scaling its Deployment by hand is unsupported and the operator may revert it. |
| Delete             | Not supported | A finalizer holds the Tenant and reports `Deleting=False`, reason `DeletionNotSupported`. See below.   |

**Deleting a Tenant.** `kubectl delete tenant <name>` marks the object for deletion, but the
`tenancy.know-me.tools/deletion-guard` finalizer is never removed by the operator. The Tenant stays in `Terminating` with
`Deleting=False` / `DeletionNotSupported`, and the tenant's namespace, instance, PVC, Secrets, database, role and address
allocation stay in place and keep working. Removal is manual and destructive; the steps are in
[Tenants](tenants.md#delete-a-tenant). The address allocation is not released.

### Product surface

- **No self-service API.** Only cluster administrators create Tenants. `Tenant.spec` has no fields, so there is no
  per-tenant configuration through Kubernetes. Within a tenant, headscale's own API (with the tenant's admin key) manages
  users, nodes and policy.
- **No automatic image or key lifecycle beyond what [Tenants](tenants.md#keys-and-secrets) describes.** Admin keys are
  replaced when the instance rejects them; they are not rotated on a schedule.
- **One replica per tenant.** Each tenant's headscale runs as a single pod with the `Recreate` strategy, so a restart
  interrupts that tenant's control plane while the pod is replaced. The shared derper also runs one
  replica. The operator runs two.
- **Capacity.** The default pools give roughly four thousand tenants (IPv4 `/22` slots in `100.64.0.0/10`), each with
  about a thousand nodes. The Postgres connection budget is usually the first limit; see
  [sizing](install.md#sizing).
- **headscale from this tree.** Released headscale images up to 0.29.x do not work with the operator. You build the image
  yourself.
- **One base domain per installation**, chosen before you create tenants.

### Verification status

- Production DNS-01 issuance was not exercised. `gateway-issuer-prod` is an unvalidated template; the DNS provider and its
  credentials are not named in this repository.
- The end-to-end boundary run (`controlplane/hack/e2e/run.sh`) passed all 19 checks (SC-1 to SC-11, SEC-1 to SEC-8)
  and the `/ts2021` spike on 2026-11-13, on k3s 1.35 with cert-manager v1.21.3 and Envoy Gateway v1.9.3. That run
  exercised the client join, `/ts2021` through Envoy, the admin and pre-auth key flows, NetworkPolicy enforcement,
  the admission policies, the `/verify` flood bounds and the Postgres connection limits described here.
- The derper runs without `-accept-connection-limit`/`-accept-connection-burst`: at the pinned tailscale version
  they make the derper exit when the limit trips (observed in the boundary run).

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
  permissions are still read access to Deployments, NetworkPolicies, HTTPRoutes and namespaces, plus namespace create and
  patch. A compromised operator can read every tenant's keys and database credentials.
- **The shared Gateway is one trust domain.** All tenants share one Envoy fleet and one wildcard certificate. A
  compromise of the Gateway affects every tenant.

## Accepted risks

These were reviewed and accepted for this release.

| ID  | Risk                                                                                                                               |
| --- | ---------------------------------------------------------------------------------------------------------------------------------- |
| A1  | The operator can `pods/exec` into pods in tenant namespaces (it bootstraps the admin key that way). Accepted because the grant is confined to tenant namespaces. |
| A2  | A compromised tenant instance can answer "admit" for any key and so open the shared relay. Mitigated by per-tenant admit metrics and logs. |
| A3  | One tenant's node can learn whether another tenant's node key is connected to the shared relay. No payload is exposed.            |
| A4  | A removed node keeps an established DERP session, and can reconnect for up to the cache TTL. See [Shared DERP](derp.md#revocation-bound). |
| A5  | In-cluster traffic to tenants (admin Bearer key, `/verify`) is plain HTTP; NetworkPolicy is the authentication. This depends on enforcement. |
| A6  | The admin key lasts 90 days with no schedule. It is replaced when the instance rejects it, and the old key is expired then.       |
| A7  | A live single-use pre-auth key always exists until first use (re-minted every 24 hours if unused).                                 |
| A8  | The operator holds a Postgres superuser.                                                                                           |
| A9  | Every tenant hostname publicly serves `/verify`, `/api/v1` and the API documentation, as headscale does. API calls need a key.    |
| A10 | All tenants share one wildcard certificate and one Envoy fleet.                                                                    |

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
- **Upgrade of older installs.** Tenants provisioned by an operator that did not stamp ownership need a one-time manual
  annotation or database comment ([Install](install.md#upgrading-an-existing-install)).
