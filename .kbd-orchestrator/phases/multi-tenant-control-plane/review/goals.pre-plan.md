# Goals

- G-01: OpenSpec change(s) define the multi-tenant control plane: tenant model, provisioning, routing, lifecycle, API and acceptance criteria
- G-02: controlplane/ is a separate Go module that provisions one headscale instance per tenant (config, database, admin API key) and manages it via the headscale gRPC/v2 API
- G-03: Hostname-based routing sends each tenant's clients, including /ts2021 noise upgrades, to its own instance
- G-04: Tenant lifecycle works end to end: create, upgrade, backup, suspend, delete, with per-tenant metrics
- G-05: deploy/ contains Kubernetes/Kustomize manifests (operator/CRD if specified) with shared DERP and no embedded credentials
- G-06: Any headscale core changes are minimal, upstream-compatible and satisfy .kbd-orchestrator/constraints.md
- G-07: Tenant-isolation threat model and security review completed with no open blocking findings
- G-08: Operator documentation in docs/multi-tenancy/ matches delivered behaviour
