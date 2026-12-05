# Tasks: lifecycle-operator-docs

Model assignments: see `.kbd-orchestrator/phases/tenant-lifecycle-hardening/plan.md` → Task model assignments, rows `tenant-lifecycle-hardening | lifecycle-operator-docs | <task id>`. Every task is owned by docs-writer. Acceptance: the operator-docs MODIFIED requirements in `specs/operator-docs/spec.md`.

## 7. Lifecycle operator documentation

- [x] 7.1 (pre-boundary, drafting) Update `tenants.md`: delete (grace and purge; emergency finalizer removal and its consequences); suspend and resume; upgrade (roll forward, no rollback); flags. Update `limitations.md`: lifecycle table, accepted-risk wording, pool arithmetic. Update `install.md`: flags and CI. These are written from the code and the contract, and verification-status statements are left as `PENDING-BOUNDARY` markers. Owner: docs-writer
- [x] 7.2 (**post-boundary**) Replace every `PENDING-BOUNDARY` marker with the boundary run's evidence (run ID, scenario verdicts), and do a verification reading of every page against the code. This runs after the boundary and before the final review, so the reviewed and archived docs cite real evidence. A docs-only edit does not invalidate product evidence. Owner: docs-writer
