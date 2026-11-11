# Tasks: provision-tenant-database

Model assignments: see `.kbd-orchestrator/phases/multi-tenant-control-plane/plan.md` → Task model assignments, rows `multi-tenant-control-plane | provision-tenant-database | <task id>`.

## 2. Per-tenant Postgres database and role on the operator-supplied server

- [x] 2.1 Implement Postgres provisioner: quoted identifiers, idempotent CREATE ROLE/DATABASE, REVOKE CONNECT FROM PUBLIC, random password, never logged
- [x] 2.2 Write the per-tenant headscale-db Secret and DatabaseReady condition with requeue on failure
- [x] 2.3 Add deploy/overlays/dev Postgres StatefulSet and controlplane/hack/dev-secrets.sh that generates the admin Secret at install time
- [x] 2.4 Add integration tests against an ephemeral Postgres proving tenant A's role cannot connect to tenant B's database
