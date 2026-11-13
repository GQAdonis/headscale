# Tasks: shared-derp-verify-fanout

Model assignments: see `.kbd-orchestrator/phases/multi-tenant-control-plane/plan.md` → Task model assignments, rows `multi-tenant-control-plane | shared-derp-verify-fanout | <task id>`.

## 5. Shared derper with control-plane /verify fan-out

- [x] 5.1 Implement /verify fan-out handler with this decision table: any explicit admit → admit and cancel outstanding calls; otherwise any timeout/error → deny (fail closed, counted in a metric); all explicit deny → deny. Bounded concurrency, per-tenant timeout, short TTL cache for admits only. Unit tests for admit+timeout, deny+timeout, all-error, all-deny
- [x] 5.2 Write deploy derper: Deployment (pinned derper build), Certificate for derp.know-me.tools, LoadBalancer 443/3478, NetworkPolicy derper->operator:verify and operator->tenant:8080
- [x] 5.3 Render the tenant derp.paths DERP map (region for derp.know-me.tools, urls empty) and include it in the config renderer golden tests
