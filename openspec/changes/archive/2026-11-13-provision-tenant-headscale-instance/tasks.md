# Tasks: provision-tenant-headscale-instance

Model assignments: see `.kbd-orchestrator/phases/multi-tenant-control-plane/plan.md` → Task model assignments, rows `multi-tenant-control-plane | provision-tenant-headscale-instance | <task id>`.

## 3. Render, run and bootstrap one headscale instance per tenant

- [x] 3.1 Implement the config renderer with server_url/base_domain safety rules mirrored from headscale and golden-file tests
- [x] 3.2 Build workload objects: ConfigMap, PVC, Deployment (Recreate, non-root, pinned image digest), Service with http and metrics ports labelled tenant=<name>
- [x] 3.3 Implement API-key bootstrap via pod exec of `headscale apikeys create`, storing the headscale-admin Secret; verify an existing key via /api/v1 and re-mint on 401
- [x] 3.4 Use gen/client/v1 to create the tenant user and a single-use pre-auth key Secret; record Secret names (never values) in status and set Ready
- [x] 3.5 Add deploy/components/monitoring with ServiceMonitor and scrape annotations keyed on tenant label
- [x] 3.6 Add envtest reconciler tests with fake exec and an httptest /api/v1 server, covering restart idempotence
