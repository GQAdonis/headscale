# Goals

Revised at plan time (2026-11-10), following operator decision 5a. The original wording is kept in `review/goals.pre-plan.md`.

- G-01: OpenSpec changes define the multi-tenant control plane (tenant model, provisioning, routing, DERP, metrics, acceptance), and each one carries a spec delta.
- G-02: `controlplane/` is a separate Go module (`replace github.com/juanfont/headscale => ../`). It provisions one headscale instance per tenant (config, Postgres database/user, admin API key bootstrapped with `headscale apikeys create` inside the tenant pod) and manages it through headscale's HTTP `/api/v1` using `gen/client/v1`.
- G-03: Hostname routing (Gateway API + Envoy Gateway) sends `<tenant>.know-me.tools`, including `/ts2021` upgrades, to that tenant's instance over TLS. This phase exercises a dev self-signed CA and ships an unvalidated cert-manager DNS-01 wildcard ClusterIssuer template for production (amended 2026-11-10 after plan review: no DNS provider named).
- G-04: Tenant **create** works end to end (CRD → ready instance → pre-auth key), each tenant gets a disjoint `/22` from `100.64.0.0/10`, and each instance can be scraped with a `tenant=<name>` label. Upgrade, backup, suspend and delete are deferred to a later phase.
- G-05: `deploy/` contains Kustomize manifests for the operator/CRD, a shared derper whose client verification goes through a control-plane `/verify` fan-out, and a dev overlay (k3d, single Postgres). No embedded credentials.
- G-06: No headscale core changes are required. Any that turn out to be needed stay minimal and upstream-compatible, and satisfy `.kbd-orchestrator/constraints.md`.
- G-07: A tenant-isolation threat model and security review are complete with no open blocking findings, and the isolation acceptance scenarios pass.
- G-08: The operator documentation in `docs/multi-tenancy/` matches delivered behaviour.
