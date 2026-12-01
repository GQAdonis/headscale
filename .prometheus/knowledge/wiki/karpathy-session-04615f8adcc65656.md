---
type: SessionRecord
id: karpathy-session-04615f8adcc65656
title: Karpathy session 04615f8adcc6
tags:
- karpathy
- session-learning
sources:
- resource: session:eb271aea-07f4-41c5-8fb1-08766dfe7135
generated:
  by: pk/1.11.0
  at: 2026-11-12T13:07:12.282905+00:00
created_at: 2026-11-12T13:07:12.282905+00:00
updated_at: 2026-11-12T13:07:12.282905+00:00
revision: 0
---

## Delta

Change 6, `tenant-isolation-acceptance`, is complete, so 6 of the 7 changes are written and committed. None of it has been built or run yet; under VLBV that happens once, in the boundary run after the docs.

**The correction round from the re-review** is committed as `9644e40e`. I spot-checked that the key fixes are in the files:
- **Pod Security pinned (NB1):** tenant namespaces the operator writes must keep Pod Security `restricted`/`latest`. That closes the last way a stolen operator token could get to cluster-admin.
- **Tenant Services restricted:** they must be plain ClusterIP with no external IPs.
- **No route filters:** tenant routes can't use filters, so traffic can't be mirrored elsewhere.
- **Database setup made recoverable:** the tenant's database role is created and tagged with the tenant ID in one transaction, before the database itself. A setup interrupted midway now recovers instead of locking the tenant out. The manual upgrade step for existing clusters is in `deploy/base/README.md`.
- **Harness can delete its test Tenants (NB2):** it removes the deletion finalizer first, so runs no longer end FAIL on cleanup.
- **Harness checks tightened:**
  - SEC-1 and SEC-2 now pass only on the specific refusal from the named policy, after first proving the probe pod can make requests at all.
  - SEC-5 takes down only alpha's database, and plants a fake stored key to prove that replaced keys get expired.
  - SEC-6 floods from several sources, joins a fresh client mid-flood, and has a phase that forces the in-flight cap to trigger.

**Worker deviations, all documented:**
- **Delete order:** Tenants are deleted first and the finalizer removed second, so the operator can't re-add it in between.
- **Wider SEC-6 phase 2:** it also lowers the in-flight cap to 1, or the cap would never actually trigger.
- **BLOCKED for broken probes:** a probe pod that can't reach even an allowed target counts as BLOCKED, not FAIL.
- **Stricter role handling:** an existing untagged database role with no database is now refused.

**Change 7 (docs) is in progress.** The docs-writer is producing seven pages under `docs/multi-tenancy/`: overview, install, tenants, DERP, metrics, limitations and troubleshooting. They're written from the code and manifests, and checked against them, because no run output exists yet. Comparing them with real run evidence is part of the final boundary gate, recorded in `execution.md`.

**After the docs:** the single boundary run you pre-authorized. That builds and tests both Go modules, renders the manifests and runs the e2e harness: SC-1 to SC-11 plus SEC-1 to SEC-8. Then the cross-model review of the full diff, and verify and archive for each change.

**KBD status:** Execute is active. 6 of the 7 real changes are complete (the counter reads 7 of 8 because of the phantom change). Current task: `multi-tenancy-operator-docs` task 1.

## Root Cause

No explicit root-cause section was captured; preserve this as a session record, not an inferred diagnosis.

## Corrective Actions

Review and promote only reusable findings.

## Session Metadata

- Harness: claude-code
- Session: eb271aea-07f4-41c5-8fb1-08766dfe7135
- Captured: 2026-11-12T13:07:11.204566Z
- Project: /Volumes/T7/Projects/references/headscale

## Changed Paths

- AGENTS.md
- CLAUDE.md
- .agent-team/
- .agents/
- .codex/
- .kbd-orchestrator/
- .kimi-code/
- .opencode/
- .qwen/
- openspec/changes/multi-tenancy-operator-docs/
