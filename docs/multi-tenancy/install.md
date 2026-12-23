# Install

This page installs the operator, the shared Gateway and the shared derper. The manifests are in `deploy/`; the operator
source is in `controlplane/`. Commands are run from the repository root.

## Prerequisites

| Requirement                           | Notes                                                                                                                                                                    |
| ------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Kubernetes 1.30 or later              | The admission policies use `ValidatingAdmissionPolicy` v1. Deleting a tenant needs `tenant-namespace-identity` enforcing, see [RBAC and admission](#rbac-and-admission). |
| A CNI that enforces NetworkPolicy     | Tenant isolation on the network depends on it. A cluster without enforcement has no isolation.                                                                           |
| cert-manager v1.21.3                  | Issues the wildcard and derper certificates.                                                                                                                             |
| Envoy Gateway v1.9.3                  | Brings the Gateway API CRDs. Provides the shared Gateway.                                                                                                                |
| LoadBalancer support                  | Two public addresses: the Gateway (443/tcp) and the derper (443/tcp, 80/tcp, 3478/udp).                                                                                  |
| DNS you control for the base domain   | See [DNS](#dns).                                                                                                                                                         |
| A DNS-01 provider for production      | Wildcard certificates need DNS-01. See [Production certificates](#production-certificates).                                                                              |
| A Postgres server and an admin Secret | See [Postgres](#postgres).                                                                                                                                               |
| Container images you build and pin    | Operator, headscale and derper. See [Images](#images).                                                                                                                   |

Install cert-manager first, then Envoy Gateway. Neither is vendored; these are the pinned commands the end-to-end
harness uses:

```sh
helm install cert-manager cert-manager --repo https://charts.jetstack.io \
  --version v1.21.3 -n cert-manager --create-namespace --set crds.enabled=true --wait

helm install eg oci://docker.io/envoyproxy/gateway-helm \
  --version v1.9.3 -n envoy-gateway-system --create-namespace --wait
```

The operator is built against Gateway API v1.6.3, the same minor as the CRDs Envoy Gateway v1.9.3 installs. If the
Gateway API CRDs are missing when the operator starts, it still runs: tenants report `RouteReady=False` with reason
`GatewayAPIUnavailable`. The operator looks for the CRDs again every 30 seconds while they are missing, so once you
install them the routes converge and HTTPRoutes are watched without restarting it.

## DNS

Create two records for your base domain (`know-me.tools` below):

| Record               | Points at                                                                             |
| -------------------- | ------------------------------------------------------------------------------------- |
| `*.know-me.tools`    | The Gateway's LoadBalancer: Service `envoy-gateway-system/envoy-tenants`.             |
| `derp.know-me.tools` | The derper's LoadBalancer: Service `controlplane-derp/derper`. A **separate** record. |

```sh
kubectl -n envoy-gateway-system get service envoy-tenants
kubectl -n controlplane-derp get service derper
```

`derp.know-me.tools` must point at the derper and never at the Gateway. The Gateway does not route `derp` (the name is
reserved and an admission policy rejects any tenant route that claims it), and the derper must terminate its own TLS and
serve STUN on 3478/udp. An exact `derp` record takes precedence over the wildcard in DNS.

## Images

Three images are built from this tree and pinned by digest. There are no published images for them.

### headscale

Build the headscale image from **this tree**, not from a released image. The operator talks to the instance's HTTP
`/api/v1`. Released images up to 0.29.x serve the older gRPC-gateway REST API instead, so none of them works. This
applies until a release that includes the HTTP API (0.30.0) ships.

The image must keep the official layout: a `headscale` binary on `PATH` (the operator runs `headscale apikeys create`
inside the pod). The end-to-end harness builds it like this:

```sh
docker build -f controlplane/hack/e2e/images/headscale.Dockerfile -t <registry>/headscale:<tag> .
docker push <registry>/headscale:<tag>
```

The operator refuses any image that is not pinned by digest, in the form `<repo>[:tag]@sha256:<64 hex>`. With no image
configured it exits with `--headscale-image is required`.

The reference reaches the operator through the immutable ConfigMap `controlplane-operator-config` (key
`headscale-image`), which the Deployment passes as `--headscale-image`. Set it in your overlay with
`behavior: replace`; a new value creates a new ConfigMap and rolls the operator:

```yaml
configMapGenerator:
  - name: controlplane-operator-config
    namespace: controlplane-system
    behavior: replace
    literals:
      - headscale-image=<repo>@sha256:<digest>
    options:
      immutable: true
```

### operator

The operator is built from the repository root, because `controlplane/go.mod` replaces `github.com/juanfont/headscale`
with `../`:

```sh
docker build -f controlplane/Dockerfile -t <registry>/headscale-controlplane:<tag> .
```

The operator is built **only by its Dockerfile**. The root `flake.nix` has no package for it and `flakehashes.json`
holds no vendor hash for `controlplane/go.mod`, so `nix build` builds headscale only. This is a recorded decision (D-04),
not an omission. For local work, `make build` in `controlplane/` writes `bin/operator`.

The base Deployment references `headscale-controlplane:dev`. Retarget and pin it with a Kustomize `images` entry:

```yaml
images:
  - name: headscale-controlplane
    newName: <registry>/headscale-controlplane
    digest: sha256:<digest>
```

### derper

Tailscale publishes no official derper image. The recipe builds `tailscale.com/cmd/derper` at the same `tailscale.com`
version as the root `go.mod`, so the relay and headscale agree on the DERP protocol:

```sh
docker build -t <registry>/derper:<tag> controlplane/hack/derper
```

The Deployment's image is the placeholder `localhost/derper-dev@sha256:SET-BY-E2E-HARNESS`, which is not a digest, so the
pod fails with `InvalidImageName` until you pin yours:

```yaml
images:
  - name: localhost/derper-dev
    newName: <registry>/derper
    digest: sha256:<digest>
```

Keep `TAILSCALE_VERSION` in `controlplane/hack/derper/Dockerfile` equal to `go list -m tailscale.com` at the repository
root.

## Postgres

The operator provisions each tenant's role and database on a Postgres server you provide. It reads the admin connection
from one Secret, `controlplane-system/postgres-admin`. The shipped RBAC lets the operator read **only** that Secret in its
own namespace. The flag `--postgres-admin-secret` (default `postgres-admin`) can name another Secret as `<name>` or
`<namespace>/<name>`, but then you must also adjust the Role.

| Key        | Required | Default    | Meaning                                                    |
| ---------- | -------- | ---------- | ---------------------------------------------------------- |
| `host`     | yes      |            | Server host name or address.                               |
| `user`     | yes      |            | Admin role. The operator holds a Postgres superuser.       |
| `password` | yes      |            | Admin password.                                            |
| `port`     | no       | `5432`     | Server port.                                               |
| `sslmode`  | no       | `require`  | A libpq `sslmode`. Tenant instances inherit the same mode. |
| `dbname`   | no       | `postgres` | Maintenance database the admin connects to.                |

Create it out of band and keep the values out of Git:

```sh
kubectl -n controlplane-system create secret generic postgres-admin \
  --from-literal=host=<host> --from-literal=user=<admin> \
  --from-file=password=<path-to-file-holding-the-password> \
  --from-literal=sslmode=require
```

For each tenant the provisioner creates role and database `hs_<name>` (the role is `LOGIN`, not a superuser, with no
other privileges), stamps both with the owning Tenant's UID and revokes `CONNECT` from `PUBLIC` on the tenant database.
When the admin Secret's `dbname` is the default `postgres`, it also revokes `CONNECT` on `postgres` and `template1`, so a
tenant role reaches only its own database; with another maintenance database those two grants are left unchanged and the
operator notes it in its debug log. Tenant passwords are not sent to the server in clear: the operator sends a SCRAM-SHA-256 verifier. On every reconcile it
also revokes `CONNECT` on the tenant database from any other role it was explicitly granted to, so a grant made out of
band to another tenant's role does not survive.

!!! warning "TLS to Postgres"

    With `sslmode=require` the connection is encrypted but the server certificate is not verified. The dev script uses
    `sslmode=disable` for its in-cluster server. Use TLS for anything beyond a throwaway cluster. The verifying modes (`verify-ca`, `verify-full`) are accepted and
    passed through to the operator and to tenant instances, but were not exercised.

### Sizing

Every tenant role gets `CONNECTION LIMIT k`, set with `--tenant-db-connection-limit` (default `8`, minimum `2`). A
tenant's headscale connection pool is rendered one below that limit. The operator refuses to create a new tenant role
when the budget would be exceeded:

```text
(tenant roles + 1) x k  >  max_connections - superuser_reserved_connections - 5
```

Tenant roles are counted as roles whose name starts with `hs_`. Existing tenants are not re-checked. Example: with
`max_connections = 100`, `superuser_reserved_connections = 3` and `k = 8`, the budget is 92 connections and the server
accepts 11 tenants; the twelfth is refused with `DatabaseRefused` (see [Troubleshooting](troubleshooting.md)). Raise
`max_connections` or lower `k` for more tenants. The limit is re-asserted on every reconcile, so a changed value applies
to existing roles. Size `k` for your busiest tenant: a tenant that needs more concurrent sessions than `k - 1` queues.

## Applying the manifests

### Development cluster (shipped overlay)

`deploy/overlays/dev` is a complete install for a throwaway cluster: the operator, a **single-instance Postgres** (dev
only), the shared Gateway with a self-signed CA issuer and the shared derper. Install cert-manager and Envoy Gateway
first. Then:

```sh
kubectl apply -k deploy/overlays/dev
controlplane/hack/dev-secrets.sh        # optional: --context <kube-context>
```

The first apply may create the Certificate before its issuer is ready; cert-manager retries. The overlay's
`headscale-image` and the derper image are placeholders, so the operator and the derper stay down until you replace them
in a Kustomization layered on the overlay (see [Images](#images)). The Postgres pod waits in
`CreateContainerConfigError` until `dev-secrets.sh` creates its Secret.

`dev-secrets.sh` generates a random 32-byte admin password and creates two Secrets with the same credentials:
`controlplane-system/postgres-admin` (read by the operator) and `controlplane-postgres/postgres-superuser` (read by the
Postgres StatefulSet). It is idempotent, does not rotate an existing password and prints only Secret names.

`deploy/overlays/dev-monitoring` adds the monitoring component to the dev overlay. It needs the Prometheus Operator CRDs,
which the dev cluster does not have by default. See [Metrics](metrics.md).

### Production

No complete production overlay ships. `deploy/overlays/prod-gateway` renders only the Gateway, the production issuer
template and the derper, so you can review them. A production install is your own overlay that combines the shipped
pieces:

```yaml
# Example only. Not shipped, not validated end to end.
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
  - ../../base
components:
  - ../../components/gateway
  - ../../components/gateway-issuer-prod
  - ../../components/derper
  - ../../components/monitoring     # only with the Prometheus Operator
images: []                           # operator and derper digests, see Images
configMapGenerator: []               # headscale image, see Images
patches: []                          # API server egress, base domain, see below
```

Your production overlay also has to bring its own Postgres (or point at yours), create the `postgres-admin` Secret and the
DNS-01 credentials Secret, and add the operator NetworkPolicy changes below.

!!! note "Production certificate issuance was not exercised"

    The development path uses a self-signed CA. Real ACME DNS-01 issuance for the wildcard and derper certificates has
    not been run. Treat `gateway-issuer-prod` as a template.

### API server egress

The operator namespace is default-deny. The base allows operator egress to the API server only to a placeholder address
(`192.0.2.1/32`, TEST-NET), so the operator cannot reach your API server until you patch NetworkPolicy
`controlplane-operator-apiserver-egress`. The dev overlay widens it to any address on 443 and 6443; do not do that in
production. Allow the API server address on its ports (the policy lists 443 and 6443):

```sh
kubectl get service kubernetes -o jsonpath='{.spec.clusterIP}{"\n"}'
kubectl get endpointslice -l kubernetes.io/service-name=kubernetes \
  -o jsonpath='{range .items[*].endpoints[*]}{.addresses[*]}{"\n"}{end}'
```

```yaml
patches:
  - target: {kind: NetworkPolicy, name: controlplane-operator-apiserver-egress}
    patch: |
      - op: replace
        path: /spec/egress/0/to
        value:
          - ipBlock: {cidr: <kubernetes Service ClusterIP>/32}
          - ipBlock: {cidr: <API server endpoint IP>/32}
```

Whether a CNI evaluates the policy before or after Service address translation varies, so the end-to-end harness allows
both the Service IP and the endpoint IPs. Add every control-plane endpoint address.

### External Postgres

NetworkPolicy `controlplane-operator-egress` allows Postgres only at pods labelled `app.kubernetes.io/name=postgres` in
namespace `controlplane-postgres` (`spec.egress[1]`). With an external or differently placed server, replace that peer:

```yaml
patches:
  - target: {kind: NetworkPolicy, name: controlplane-operator-egress}
    patch: |
      - op: replace
        path: /spec/egress/1/to
        value:
          - ipBlock: {cidr: 10.20.30.40/32}
```

Tenant headscale pods reach Postgres through a per-tenant policy the operator writes from `--postgres-namespace` and
`--postgres-pod-selector`. Those select pods only, so a Postgres **outside** the cluster also needs a change to that
policy, which the operator does not support. Run Postgres inside the cluster, or set the two flags to match where it
runs.

### Changing the base domain

Kustomize cannot template, so the base domain is written out wherever it is marked `# base-domain`
(`grep -rn base-domain deploy/components`). For `example.org`, patch in your overlay:

```yaml
patches:
  - target: {group: gateway.networking.k8s.io, kind: Gateway, name: tenants}
    patch: |
      - op: replace
        path: /spec/listeners/0/hostname
        value: "*.example.org"
  - target: {group: cert-manager.io, kind: Certificate, name: tenant-wildcard}
    patch: |
      - op: replace
        path: /spec/dnsNames
        value: ["*.example.org", "example.org"]
  - target: {group: admissionregistration.k8s.io, kind: ValidatingAdmissionPolicy, name: tenant-route-hostnames}
    patch: |
      - op: replace
        path: /spec/variables/0/expression
        value: "'example.org'"
  # with gateway-issuer-prod, also:
  - target: {group: cert-manager.io, kind: ClusterIssuer, name: tenant-wildcard}
    patch: |
      - op: replace
        path: /spec/acme/solvers/0/selector/dnsZones
        value: ["example.org"]
  # the operator, last flag wins:
  - target: {kind: Deployment, name: controlplane-operator}
    patch: |
      - op: add
        path: /spec/template/spec/containers/0/args/-
        value: --base-domain=example.org
```

In the derper component, also patch the Certificate's `dnsNames`, the derper's `-hostname` argument and the two projected
certificate file names (`<hostname>.crt` and `<hostname>.key`), or pass `--derp-hostname` to the operator so tenant DERP
maps name the relay you run.

## Verify the install

```sh
kubectl -n controlplane-system rollout status deployment/controlplane-operator
kubectl get validatingadmissionpolicy,validatingadmissionpolicybinding tenant-namespace-identity
kubectl -n controlplane-derp rollout status deployment/derper
kubectl -n envoy-gateway-system get gateway tenants
kubectl get tenants
```

The Gateway should report `Programmed`. Then continue with [Tenants](tenants.md).

## Operator flags

The shipped Deployment sets the flags it needs. These are all the flags, with their defaults.

| Flag                              | Default                                                 | Meaning                                                                                                                                                                                                                                                                                                                                                                                                    |
| --------------------------------- | ------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--headscale-image`               | none, required                                          | Digest-pinned tenant image. Set from `controlplane-operator-config`.                                                                                                                                                                                                                                                                                                                                       |
| `--allowed-image-repositories`    | empty: the repository of `--headscale-image`            | Comma-separated repositories, or prefixes ending in `/`, a Tenant's `spec.headscaleImage` may come from. Entries carry no tag, digest or uppercase. Each entry needs a path component (`ghcr.io/org/headscale`); a bare registry such as `ghcr.io` or `localhost:5000` is refused at start, and allowing a whole registry takes a trailing `/` (`ghcr.io/`). `--headscale-image` itself is always allowed. |
| `--deletion-grace-period`         | `168h`                                                  | How long a deleted Tenant stays quiesced before its purge. Must be greater than 0. Headscale duration syntax (`7d` equals `168h`).                                                                                                                                                                                                                                                                         |
| `--prefix-quarantine`             | `720h`                                                  | How long a purged tenant's prefixes stay unavailable. `0` makes them reusable at once; unsafe outside tests.                                                                                                                                                                                                                                                                                               |
| `--base-domain`                   | `know-me.tools`                                         | Tenants are served at `https://<tenant>.<base-domain>`.                                                                                                                                                                                                                                                                                                                                                    |
| `--namespace`                     | `$POD_NAMESPACE`                                        | Holds the address ledger and the leader-election lease.                                                                                                                                                                                                                                                                                                                                                    |
| `--leader-elect`                  | `false` (the Deployment sets it)                        | Only one replica reconciles. `/verify` is answered by every replica.                                                                                                                                                                                                                                                                                                                                       |
| `--metrics-bind-address`          | `:8080`                                                 | Operator metrics. `0` disables.                                                                                                                                                                                                                                                                                                                                                                            |
| `--health-probe-bind-address`     | `:8082`                                                 | `/healthz` and `/readyz`.                                                                                                                                                                                                                                                                                                                                                                                  |
| `--max-concurrent-reconciles`     | `2`                                                     | Parallel Tenant reconciles.                                                                                                                                                                                                                                                                                                                                                                                |
| `--service-account`               | `controlplane-operator`                                 | The operator's ServiceAccount; an admission policy pins it to `controlplane-system/controlplane-operator`.                                                                                                                                                                                                                                                                                                 |
| `--ledger-configmap`              | `tenant-address-ledger`                                 | Address ledger ConfigMap. The Role grants access to this name only.                                                                                                                                                                                                                                                                                                                                        |
| `--postgres-admin-secret`         | `postgres-admin`                                        | Admin Secret, `<name>` or `<namespace>/<name>`.                                                                                                                                                                                                                                                                                                                                                            |
| `--tenant-db-connection-limit`    | `8` (the Deployment sets `8`)                           | Per-role `CONNECTION LIMIT`, at least `2`.                                                                                                                                                                                                                                                                                                                                                                 |
| `--api-key-expiration`            | `90d`                                                   | Lifetime of minted admin API keys (`ms`, `s`, `m`, `h`, `d`, `w`, `y`). Must be greater than 0: `0d` or `0s` refuse to start.                                                                                                                                                                                                                                                                              |
| `--preauth-key-expiration`        | `24h`                                                   | Lifetime of the tenant's single-use pre-auth key.                                                                                                                                                                                                                                                                                                                                                          |
| `--headscale-log-level`           | `info`                                                  | `log.level` of tenant instances.                                                                                                                                                                                                                                                                                                                                                                           |
| `--default-sign-in-issuer`        | empty (the Deployment sets `https://oauth.know-me.tools`) | Sign-in service of tenants whose `spec.signIn` names none ([Tenants](tenants.md#let-people-sign-in-with-an-account)). An `https` address on port 443. |
| `--headscale-storage-size`        | `64Mi`                                                  | Size of each tenant PVC (holds the noise key).                                                                                                                                                                                                                                                                                                                                                             |
| `--headscale-storage-class`       | cluster default                                         | StorageClass of tenant PVCs.                                                                                                                                                                                                                                                                                                                                                                               |
| `--gateway`                       | `envoy-gateway-system/tenants`                          | Shared Gateway tenant HTTPRoutes attach to.                                                                                                                                                                                                                                                                                                                                                                |
| `--gateway-listener`              | `https`                                                 | Listener serving `*.<base-domain>`.                                                                                                                                                                                                                                                                                                                                                                        |
| `--gateway-namespace`             | `envoy-gateway-system`                                  | Namespace of the Gateway's Envoy pods, admitted to tenants on 8080.                                                                                                                                                                                                                                                                                                                                        |
| `--gateway-controller-name`       | `gateway.envoyproxy.io/gatewayclass-controller`         | `controllerName` of the GatewayClass serving `--gateway`; only route status written by it counts as acceptance.                                                                                                                                                                                                                                                                                            |
| `--gateway-pod-selector`          | owning-gateway labels of `envoy-gateway-system/tenants` | Selects the Envoy pods. Must not be empty.                                                                                                                                                                                                                                                                                                                                                                 |
| `--postgres-namespace`            | `controlplane-postgres`                                 | Namespace of Postgres, reachable from tenants on 5432.                                                                                                                                                                                                                                                                                                                                                     |
| `--postgres-pod-selector`         | `app.kubernetes.io/name=postgres`                       | Selects the Postgres pods.                                                                                                                                                                                                                                                                                                                                                                                 |
| `--dns-namespace`                 | `kube-system`                                           | Cluster DNS namespace.                                                                                                                                                                                                                                                                                                                                                                                     |
| `--dns-pod-selector`              | `k8s-app=kube-dns`                                      | Selects cluster DNS pods.                                                                                                                                                                                                                                                                                                                                                                                  |
| `--operator-pod-selector`         | `app.kubernetes.io/name=controlplane-operator`          | Operator pods admitted to tenants on 8080. Must not be empty.                                                                                                                                                                                                                                                                                                                                              |
| `--monitoring-namespace-selector` | `tenancy.know-me.tools/metrics-scraper=true`            | Namespaces admitted to tenant metrics on 9090. Must not be empty.                                                                                                                                                                                                                                                                                                                                          |
| `--derp-hostname`                 | `derp.<base-domain>`                                    | Hostname of the shared relay in each tenant's DERP map.                                                                                                                                                                                                                                                                                                                                                    |
| `--derp-region-id`                | `900`                                                   | DERP region ID (900-999).                                                                                                                                                                                                                                                                                                                                                                                  |
| `--derp-region-code`              | `know-me`                                               | DERP region code.                                                                                                                                                                                                                                                                                                                                                                                          |
| `--derp-region-name`              | `know-me shared DERP`                                   | DERP region name.                                                                                                                                                                                                                                                                                                                                                                                          |
| `--derp-stun-port`                | `3478`                                                  | STUN port advertised in the DERP map.                                                                                                                                                                                                                                                                                                                                                                      |
| `--derp-port`                     | `443`                                                   | HTTPS port advertised in the DERP map.                                                                                                                                                                                                                                                                                                                                                                     |
| `--verify-addr`                   | `:8081`                                                 | `/verify` listener. `0` disables it, and the derper then fails closed for everyone.                                                                                                                                                                                                                                                                                                                        |
| `--verify-tenant-timeout`         | `2s`                                                    | Timeout of each tenant `/verify` call.                                                                                                                                                                                                                                                                                                                                                                     |
| `--verify-deadline`               | `4s`                                                    | Overall deadline of one verification; below the derper's 5s timeout.                                                                                                                                                                                                                                                                                                                                       |
| `--verify-concurrency`            | `16`                                                    | Concurrent tenant calls per verification.                                                                                                                                                                                                                                                                                                                                                                  |
| `--verify-cache-ttl`              | `10s`                                                   | Admit cache lifetime; `0` disables, at most `1m`.                                                                                                                                                                                                                                                                                                                                                          |
| `--verify-cache-size`             | `10000`                                                 | Maximum cached admits.                                                                                                                                                                                                                                                                                                                                                                                     |
| `--verify-global-inflight`        | `64`                                                    | Verifications fanning out at once; beyond it requests are denied (`overloaded`).                                                                                                                                                                                                                                                                                                                           |
| `--verify-per-source-rate`        | `2` (per second)                                        | Verifications per client address; beyond it requests are denied (`rate_limited`).                                                                                                                                                                                                                                                                                                                          |
| `--verify-per-source-burst`       | `10`                                                    | Burst of the per-source rate.                                                                                                                                                                                                                                                                                                                                                                              |

The namespace flags (`--gateway-namespace`, `--postgres-namespace`, `--dns-namespace`) must be valid namespace names and
must not start with `tenant-`. The operator also accepts the standard controller-runtime `--zap-*` logging flags.

### Lifecycle flags

`--deletion-grace-period` and `--prefix-quarantine` take headscale's duration syntax, the one `--api-key-expiration`
uses. The shipped Deployment does not set them, so the defaults apply. A zero or negative grace period, or a negative
quarantine, refuses to start with an error that names the flag. To change one, add an argument in your overlay; the last
occurrence of a flag wins:

```yaml
patches:
  - target: {kind: Deployment, name: controlplane-operator}
    patch: |
      - op: add
        path: /spec/template/spec/containers/0/args/-
        value: --deletion-grace-period=72h
```

The grace period applies to deletions in progress: a longer value extends them, a shorter one never shortens a purge
time already recorded. The quarantine applies when a purge releases its prefixes, and the ledger keeps the release time
of each record, so a changed value also applies to records that already exist. See
[Limitations](limitations.md#address-pool-and-quarantine) for what it does to pool capacity.

`--allowed-image-repositories` is what lets an administrator point a tenant at a different headscale build. Leave it
empty to allow only the repository of `--headscale-image`; list the repositories you build into otherwise. Every entry
must name a path below a registry (`ghcr.io/org/headscale`, or the prefix `ghcr.io/org/`). A bare host such as
`ghcr.io` would admit every image that registry serves, so the operator refuses it and does not start; if you really
mean the whole registry, write it with a trailing `/` (`ghcr.io/`). An entry matches its own repository and the
repositories below it on a `/` boundary: `ghcr.io/org/headscale` allows `ghcr.io/org/headscale/dev` but not
`ghcr.io/org/headscale-evil`.

## RBAC and admission

Tenant deletion adds three permissions, all in `deploy/base`:

| Grant                                                                                                                                    | Where                                                                      |
| ---------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------- |
| `namespaces` verb `delete`, cluster-wide                                                                                                 | ClusterRole `controlplane-operator`                                        |
| `get` on the ValidatingAdmissionPolicy and binding named `tenant-namespace-identity`, and nothing else in `admissionregistration.k8s.io` | ClusterRole `controlplane-operator`                                        |
| `httproutes` verb `delete`, only for the name `headscale`                                                                                | ClusterRole `controlplane-tenant-workload`, bound in each tenant namespace |

RBAC cannot restrict a delete to namespaces named `tenant-*`. That confinement is the admission policy
`tenant-namespace-identity` (rule 5): the operator's ServiceAccount may delete a namespace only if it is named
`tenant-<name>`, carries the label `tenancy.know-me.tools/tenant=<name>` and has a `tenant-uid` annotation. The policy
has `failurePolicy: Fail` and its binding denies and does not narrow what the policy matches.

The operator does not trust that this is in place. Before it deletes a tenant namespace it reads the policy and the
binding, and it **refuses to purge** while either is absent, or the policy does not fail closed or does not match
namespace `DELETE`, or the binding does not use `Deny`, or the cluster is below Kubernetes 1.30. The tenant then reports
`Deleting=False` with reason `PurgeFailed` and keeps its data (see [Troubleshooting](troubleshooting.md#deleting)).
`kubectl apply -k` of `deploy/base` installs the policy and the binding. If you replace the base, keep both. Installing
the operator under another namespace or ServiceAccount needs the same overlay patch the other admission policies need
(`variables.isOperator`).

## Continuous integration

The fork adds four workflows to the repository's own. They are kept out of pull requests to upstream headscale.

| Workflow           | Runs when                                                                                                | What it does                                                                                                                                                                                                            |
| ------------------ | -------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `controlplane.yml` | `controlplane/**`, `deploy/**`, `gen/client/v1/**` or the workflow change                                | Builds, tests and lints the operator and renders `deploy/` (jobs below). Publishes nothing.                                                                                                                             |
| `deploy-ssr.yml`   | A push to `main` touching `controlplane/**`, `deploy/**`, `gen/client/v1/**` or the workflow; or by hand | Builds the operator, headscale and derper images, pushes them to the `ssr` registry and deploys `deploy/overlays/ssr` with each image pinned by digest. See [the production install](manual.md#the-production-install). |
| `agent-skills.yml` | Changes to `agent-skills/**`, the plugin marketplaces or the MCP server; an `mcp-v*` tag                 | Validates the agent skills; on a tag, builds `headscale-mcp` for Linux and macOS, attests its provenance and publishes a release. See [AI agent skills](../ref/integration/agent-skills.md).                            |
| `docs-pages.yml`   | A push to `main` touching `docs/**`, `mkdocs.yml`, `mkdocs.fork.yml` or the workflow; or by hand         | Builds the documentation with `mkdocs.fork.yml` and publishes it to GitHub Pages at <https://gqadonis.github.io/headscale/>. It replaces upstream's `Deploy docs`. It never deploys the control plane.                  |

`controlplane.yml` is separate from the repository's own workflows because those run from the repository root, and the
root `go build ./...` and `go test ./...` never descend into `controlplane/`, which has its own `go.mod`. Its three jobs:

| Job      | What it runs                                                                                                                                                                                 |
| -------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `go`     | In `controlplane/`: `go mod tidy` is clean, `make verify-generated`, build, vet, the import guard, `make test` (unit and envtest), `make test-postgres` (needs Docker) and `make test-race`. |
| `lint`   | `golangci-lint` v2.15.0 in `controlplane/`.                                                                                                                                                  |
| `deploy` | `kustomize build` of `deploy/base` and every `deploy/overlays/*`, the rendered-policy checks, and the ServiceMonitor relabel check with its negative control.                                |

The same targets run locally from `controlplane/`; see `controlplane/README.md`. For the root module's own tests: on
macOS the root `go test` needs a short `TMPDIR`, and `hscontrol/servertest` needs a timeout over 10 minutes.

!!! warning "Merging to `main` can deploy to production"

    `deploy-ssr.yml` is triggered by `gen/client/v1/**` and by its own file as well as by `controlplane/**` and
    `deploy/**`. An upstream sync that regenerates the API client, or a change to the workflow alone, therefore deploys
    too. Every deploy builds a new headscale image and restarts each tenant without its own `spec.headscaleImage`.

### Upstream workflows disabled in the fork

The fork runs on GitHub-hosted runners only, and a personal account gets 20 concurrent jobs. Upstream's CI came in with
the upstream syncs, and on its own it filled every runner. One `integration` run is 184 jobs and about 500 runner-minutes,
so `deploy-ssr.yml` queued behind it for over half an hour. GitHub has no job priority. To keep the deploy's runners
free, these upstream workflows are disabled in the repository's Actions settings (`gh workflow disable`):

- `integration` (`test-integration.yaml`) and `integration-android` (`test-integration-android.yaml`)
- `Check integration tests workflow` (`check-tests.yaml`), which only checks the `integration` matrix
- `Nix Flake Checks` (`nix-checks.yml`) and `NixOS Module Tests` (`nix-module-test.yml`)
- `tailscale-action integration` (`tailscale-action-integration.yaml`), which ran on every push to `main`
- `Deploy docs` (`docs-deploy.yml`), which publishes upstream's documentation site with `mike` to a `gh-pages` branch;
  `docs-pages.yml` publishes the fork's site instead
- `Vouch - Check PR` (`vouch-check-pr.yml`), which auto-closes pull requests from authors not on upstream's vouch list

The workflow files stay unchanged. Disabling is a setting, not an edit, so upstream syncs merge them without conflicts and
they stay disabled. `Build`, `Server Tests`, `Check Generated Files` and `Release checks` still run on pull requests and
pushes to `main`, and `Test documentation build` on pull requests. They catch most regressions in the core code. CI no
longer runs `zizmor`, which was a `Nix Flake Checks` job. The pre-commit hooks still run it locally. A push to `main` now uses
about 14 jobs, so the deploy gets a runner straight away. Upstream's scheduled and issue workflows (`stale`,
`needs-more-info`, `Version Bump` and others) stay enabled because they skip outside `juanfont/headscale`.

Nothing runs the integration suite automatically any more. Run it for an upstream sync or any pull request that changes
`hscontrol/`. Either run single tests locally with `go run ./cmd/hi` (see `cmd/hi/README.md`), or enable the workflow for
that pull request and disable it again afterwards:

```sh
gh workflow enable test-integration.yaml --repo GQAdonis/headscale
gh run rerun <run-id> --repo GQAdonis/headscale   # or push a commit to the pull request
gh workflow disable test-integration.yaml --repo GQAdonis/headscale   # once the run is done
```

Do not merge while it is running: merging does not cancel a pull request's runs, so they keep their runners and the
deploy queues behind them. Check what is enabled with `gh workflow list --all --repo GQAdonis/headscale`.

### Writing workflow steps

The fork follows upstream's rules in `.github/AGENTS.md`, which the `actions-lock` and `zizmor` checks enforce:

- Name each action by its exact release tag (`actions/checkout@v7.0.1`), never a floating major (`@v7`) or a bare
  commit. The commit lives in `.github/workflows/actions.lock`; regenerate it with `gh-actions-lock` from the dev shell
  after changing any `uses:` line, and commit it with the change.
- Check out with `persist-credentials: false` unless a later step pushes with the token.

### Known failing checks

These checks fail on the fork's `main` and are not caused by the control plane or the agent skills. Upstream's CI passes
them on the identical core code. The first five are jobs of `Nix Flake Checks`, which is now disabled in the fork (see
above). They fail again if it is re-enabled.

| Check                                        | Failure                                                                                  | Status                                                              |
| -------------------------------------------- | ---------------------------------------------------------------------------------------- | ------------------------------------------------------------------- |
| `build`, `gotest`, `gorace`, `golangci-lint` | Nix's Go module step stops with "updates to go.mod needed"                               | Cause not found. A local `go mod vendor` succeeds on the same tree. |
| `formatting`                                 | `treefmt` would reformat fork files (control plane READMEs, `deploy/` YAML, `openspec/`) | Not yet reformatted.                                                |
| `build, vet, test` (`controlplane.yml`)      | Fails on `main`                                                                          | Not yet investigated. Run the same targets locally.                 |

## Upgrading an existing install

The operator binds tenant resources to the Tenant object's UID and refuses anything it cannot attribute. It never repairs
that on its own. Tenants provisioned by an operator that did not stamp ownership therefore stop at `NamespaceConflict` or
`DatabaseRefused` after the upgrade until an administrator vouches for them once. Do this only for objects you know
belong to that Tenant (for example, the Tenant was never deleted and recreated).

1. **Namespace** (`NamespaceConflict`, missing `tenancy.know-me.tools/tenant-uid`). Only the operator ServiceAccount may
   write the annotation, so annotate while impersonating it (cluster-admin can impersonate):

    ```sh
    t=alpha
    uid=$(kubectl get tenant "$t" -o jsonpath='{.metadata.uid}')
    kubectl --as=system:serviceaccount:controlplane-system:controlplane-operator \
      annotate namespace "tenant-$t" "tenancy.know-me.tools/tenant-uid=$uid"
    ```

    The namespace must already carry `tenancy.know-me.tools/tenant=$t` and Pod Security `restricted`/`latest`.

1. **Database** (`DatabaseRefused`). Stamp the role; the operator then accepts the unstamped database that role owns and
   stamps it:

    The role is named `hs_` plus the Tenant name with every hyphen mapped to an underscore (`team-a` becomes
    `hs_team_a`):

    ```sh
    db=hs_$(printf '%s' "$t" | tr '-' '_')
    psql -h <postgres> -U <admin> -d postgres \
      -c "COMMENT ON ROLE ${db} IS 'tenancy.know-me.tools/tenant-uid=${uid}'"
    ```

    A database already stamped with this UID needs nothing; its unstamped role is stamped automatically.

The same refusal protects against deleting and recreating a Tenant under the same name: the new object has a new UID and
does not inherit the old namespace, role or database.

### Upgrading the operator to the lifecycle release

Apply the manifests again (`kubectl apply -k` of your overlay). That updates the Tenant CRD with the new fields
(`spec.suspend`, `spec.headscaleImage`, `status.purgeAfter`, `status.headscaleImage`), the operator's RBAC and the
`tenant-namespace-identity` policy. Existing tenants converge unchanged. A Tenant that was deleted under an earlier
operator, and sits in `Terminating` with `DeletionNotSupported`, is now processed: it is quiesced at the first reconcile
and purged after a full `--deletion-grace-period` from that moment. If you do not want it purged, do not leave it deleted:
there is no way to cancel a deletion (see [Tenants](tenants.md#the-grace-period)).

Upgrading the headscale version of a tenant is done with `spec.headscaleImage`, and is roll forward only. See
[Tenants](tenants.md#upgrade-a-tenants-headscale) and [Limitations](limitations.md#tenant-lifecycle).
