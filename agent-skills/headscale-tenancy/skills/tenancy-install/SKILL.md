---
name: tenancy-install
description: Installs, deploys, upgrades and inspects the headscale multi-tenant control plane on Kubernetes, covering prerequisites, the three images, Kustomize overlays, DNS records, operator flags and the GitHub Actions deploy to the production cluster. Use when the user asks to "install the headscale control plane", "deploy the operator", "set up multi-tenant headscale", "what DNS records do I need", "run the deploy workflow", "change an operator flag", "is the control plane healthy", or "upgrade the operator".
license: BSD-3-Clause
compatibility: Requires kubectl with cluster-administrator access, kustomize, and a checkout of the headscale fork that contains controlplane/ and deploy/. The deploy workflow needs the gh CLI.
metadata:
  author: GQAdonis
  version: "0.1.0"
---

# Install and run the control plane

The control plane is an operator, a shared Postgres, a shared Envoy Gateway listener and a shared DERP relay. Tenants are
created on top of it with the `tenant-create` skill.

Work from a checkout of the repository. The authoritative pages are `docs/multi-tenancy/install.md` (procedure and every
operator flag) and `docs/multi-tenancy/manual.md` (guided tour). Read the relevant section before changing anything;
this skill is the map, not a replacement.

## Is it healthy

```sh
kubectl -n controlplane-system get deploy,pods         # operator: 2 replicas, one leader
kubectl -n controlplane-postgres get statefulset,pvc
kubectl -n controlplane-derp get deploy,service        # relay and its LoadBalancer address
kubectl get crd tenants.tenancy.know-me.tools
kubectl get tenants
```

## What an install needs

| Piece            | Requirement                                                                                          |
| ---------------- | ---------------------------------------------------------------------------------------------------- |
| Cluster          | A CNI that enforces NetworkPolicy; ValidatingAdmissionPolicy support; a default StorageClass.        |
| Envoy Gateway    | Installed, with a listener for `*.<base-domain>` and a wildcard certificate.                         |
| Images           | Operator, headscale and derper, built from the repository and pinned by digest. Released headscale images do not work. |
| Postgres         | One server the operator can administer; Secret `postgres-admin` in `controlplane-system`.            |
| DNS              | `*.<base-domain>` (or one record per tenant) to the Gateway; `derp.<base-domain>` to the relay's own LoadBalancer. The two addresses must differ. |

## Overlays

| Overlay                         | Use                                                                           |
| ------------------------------- | ----------------------------------------------------------------------------- |
| `deploy/overlays/dev`           | A development cluster: own Gateway, dev CA, single Postgres.                  |
| `deploy/overlays/dev-monitoring`| The same plus a ServiceMonitor.                                               |
| `deploy/overlays/prod-gateway`  | A template for a Gateway with a DNS-01 issuer. Not validated end to end.      |
| `deploy/overlays/ssr`           | The production install: reuses the cluster's shared Gateway and wildcard certificate. |

Render and check before applying anything:

```sh
kustomize build deploy/overlays/<name> | less
controlplane/hack/check-deploy.sh deploy        # every overlay builds, no Secret data, RBAC has no wildcards
```

Image references in the overlays are placeholders. An overlay applied as-is starts nothing; images are pinned by digest
at deploy time.

## The production deploy

`.github/workflows/deploy-ssr.yml` builds the three images, pushes them, applies the overlay with digests, copies the
wildcard certificate for the relay, adds the tenant listener to the shared Gateway and waits for rollouts. It runs on
pushes to `main` that touch `controlplane/`, `deploy/` or `gen/client/v1/`, and by hand:

```sh
gh workflow run deploy-ssr.yml --repo <owner>/headscale --ref main
gh run watch --repo <owner>/headscale
```

Its summary lists the two public addresses for DNS.

**Every run restarts every tenant** that has no image override, all at once, because a new headscale image is built each
time. Say this and get a yes before triggering it. Pin a tenant with the `tenant-lifecycle` skill to keep it on a known
build.

## Change an operator flag

Flags live in the operator Deployment's `args`, set by the overlay (for production,
`deploy/overlays/ssr/operator.yaml`, which replaces the whole list). Change the file, render, review the diff, commit,
and let the deploy apply it. Do not `kubectl edit` the Deployment: the next deploy reverts it.

Flags that matter most:

| Flag                           | Default  | Effect                                                             |
| ------------------------------ | -------- | ------------------------------------------------------------------ |
| `--base-domain`                | `know-me.tools` | Tenants are served at `<tenant>.<base-domain>`. Choose before creating tenants. |
| `--headscale-image`            | required | Default image of every tenant. Changing it restarts them all.      |
| `--allowed-image-repositories` | own repo | Where a per-tenant image may come from.                            |
| `--deletion-grace-period`      | `168h`   | How long a deleted tenant's data is kept.                          |
| `--prefix-quarantine`          | `720h`   | How long freed address ranges stay unused.                         |
| `--tenant-db-connection-limit` | `8`      | Postgres connections per tenant; the usual capacity limit.         |

## Rules

- Never commit a Secret or a credential to the repository. Postgres admin credentials are generated in the cluster by
  `controlplane/hack/dev-secrets.sh`.
- On a cluster shared with other applications, change only what this install owns. The production overlay adds one
  listener to someone else's Gateway by server-side apply; do not edit that Gateway any other way.
- Certificate renewal is manual where the wildcard certificate is: after renewing, re-run the deploy and restart the
  relay (see the `tenancy-relay` skill).
- No backups are configured by the install. Arrange them before tenants hold data that matters.
- Changing the base domain changes every tenant's hostname.
