# Tasks: route-tenant-hostnames

Model assignments: see `.kbd-orchestrator/phases/multi-tenant-control-plane/plan.md` → Task model assignments, rows `multi-tenant-control-plane | route-tenant-hostnames | <task id>`.

## 4. Gateway API routing of <tenant>.know-me.tools including /ts2021

- [x] 4.1 Spike on k3d: stock headscale behind Envoy Gateway, real tailscale client registers through /ts2021; record the exact upgrade configuration that works
- [x] 4.2 Write deploy gateway: GatewayClass, shared Gateway listener, wildcard Certificate, ClusterIssuer (prod DNS-01 placeholder, dev self-signed CA), upgrade policy from 4.1
- [x] 4.3 Reconciler emits per-tenant HTTPRoute (hostname <t>.know-me.tools to the tenant Service) and the namespace selector allowing tenant routes
