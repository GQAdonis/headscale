# deploy/base

The cloud- and environment-agnostic operator install. Overlays
(`deploy/overlays/<env>`) set the image, replicas, resources, the API server
address and anything cluster-specific. `controlplane/hack/check-deploy.sh`
renders every entry point and fails on policy violations
(`controlplane/hack/check_rendered.py`).

## Admission policies

All four are cluster-scoped `ValidatingAdmissionPolicy` objects
(Kubernetes 1.30+), `failurePolicy: Fail`, bound with `validationActions:
[Deny]`.

| Policy | Where | What it refuses |
|---|---|---|
| `tenant-namespace-identity` | `admission/` | anyone but the operator setting or changing the tenant label or `tenant-uid` annotation; a tenant label `<t>` on any namespace but `tenant-<t>`; the operator writing a non-`tenant-*` namespace; the operator writing a namespace without `pod-security.kubernetes.io/enforce: restricted` and `enforce-version: latest` (re-review 6.6, NB1) |
| `controlplane-operator-rolebinding-scope` | `admission/` | operator RoleBindings outside its own tenant namespaces, to any role but `controlplane-tenant-workload`, or for any subject but itself |
| `tenant-service-type` | `admission/` | in tenant-labelled namespaces, any Service that is not `ClusterIP` or that sets `externalIPs` (LoadBalancer, NodePort, ExternalName; CVE-2020-8554 class; re-review 6.6, NM2) |
| `tenant-route-hostnames` | `deploy/components/gateway` | tenant routes for another hostname or namespace, to another Gateway or backend, or with any filter (re-review 6.6, NL2) |

The Pod Security pin constrains only the operator ServiceAccount. A cluster
administrator can still relabel a tenant namespace deliberately; the
operator restores `restricted`/`latest` on its next reconcile.

## Upgrading from an operator that did not stamp ownership

Security review 6.4 (M4, H1) and re-review 6.6 (NM1) bind tenant resources
to the Tenant object's UID. The operator refuses anything it cannot
attribute, and never repairs that on its own, so tenants provisioned by an
older operator stop at `DatabaseRefused` or `NamespaceConflict` after the
upgrade until an administrator vouches for them once:

1. Namespace (`NamespaceConflict`, missing `tenancy.know-me.tools/tenant-uid`).
   Only the operator ServiceAccount may write the annotation, so annotate by
   impersonating it (cluster-admin can impersonate):

   ```sh
   t=alpha
   uid=$(kubectl get tenant "$t" -o jsonpath='{.metadata.uid}')
   kubectl --as=system:serviceaccount:controlplane-system:controlplane-operator \
     annotate namespace "tenant-$t" "tenancy.know-me.tools/tenant-uid=$uid"
   ```

   The namespace must already carry `tenancy.know-me.tools/tenant=$t` and
   Pod Security `restricted`/`latest` (older operators wrote both).

2. Database (`DatabaseRefused`). Stamp the role; the operator then accepts
   the unstamped database it owns and stamps that itself:

   The role and database are named `hs_` plus the Tenant name with every
   hyphen mapped to an underscore (`team-a` → `hs_team_a`), as
   `internal/naming` derives them; the raw name would neither name the role
   nor be valid unquoted SQL:

   ```sh
   db=hs_$(printf '%s' "$t" | tr '-' '_')
   psql -h <postgres> -U <admin> -d postgres \
     -c "COMMENT ON ROLE ${db} IS 'tenancy.know-me.tools/tenant-uid=${uid}'"
   ```

   Do this only for a role and database you know belong to this Tenant
   object (for example, the Tenant was never deleted and recreated). A
   database already stamped with this UID needs nothing: its unstamped role
   is stamped automatically.

The same refusal protects against a Tenant that is deleted and recreated
under the same name: the new object has a new UID and does not inherit the
old namespace, role or database.

## Residual exposures (documented, not prevented)

- **Deployment env in other namespaces (re-review 6.6, NL3).** The operator
  ClusterRole keeps cluster-wide `get/list/watch` on `deployments` (its
  informer). Any credential written inline in a Deployment's `env` anywhere
  in the cluster is readable by the operator. Keep credentials in Secrets
  (`valueFrom.secretKeyRef`, `envFrom.secretRef`); the operator has no
  cluster-wide Secret access.
- **External Postgres (re-review 6.6, NL6).** NetworkPolicy
  `controlplane-operator-egress` allows Postgres only at pods
  `app.kubernetes.io/name=postgres` in namespace `controlplane-postgres`
  (`spec.egress[1]`, the dev overlay's in-cluster server). With an external
  or differently placed Postgres the operator cannot provision tenants until
  an overlay replaces that peer, for example:

  ```yaml
  patches:
    - target: {kind: NetworkPolicy, name: controlplane-operator-egress}
      patch: |
        - op: replace
          path: /spec/egress/1/to
          value:
            - ipBlock: {cidr: 10.20.30.40/32}
  ```

  Keep the peer as narrow as the server's address allows. Tenant headscale
  pods reach Postgres through the per-tenant NetworkPolicy the operator
  writes from `--postgres-namespace` and `--postgres-pod-selector`; those
  select pods only, so a Postgres outside the cluster also needs a change to
  that policy, which the operator does not support today.
