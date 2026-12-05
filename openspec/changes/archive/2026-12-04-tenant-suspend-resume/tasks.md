# Tasks: tenant-suspend-resume

Model assignments: see `.kbd-orchestrator/phases/tenant-lifecycle-hardening/plan.md` → Task model assignments, rows `tenant-lifecycle-hardening | tenant-suspend-resume | <task id>`. Every task is owned by controlplane-engineer. Acceptance criteria are in design.md → Task ownership and acceptance.

## 4. Suspend and resume a tenant

- [x] 4.1 Suspend and resume. Owner: controlplane-engineer
  - `suspend: true` sets Deployment replicas to 0, `Suspended=True`, and `Ready=False/Suspended`.
  - The admin-key and pre-auth stages are skipped and not marked failed.
  - No keys are rotated or minted while suspended.
  - `suspend: false` restores 1 replica with the same PVC.
  - When the instance is Ready again, the key stages run normally without minting new keys (the existing rotation rules apply).
  - **Delete takes precedence:** once `deletionTimestamp` is set, `spec.suspend` is ignored. A deleting Tenant patched to `suspend: false` stays at 0 replicas.
  - envtest: suspend, resume, no new pre-auth key minted, and a deleting Tenant that stays at 0 after `suspend: false`.
