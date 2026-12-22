---
type: SessionRecord
id: karpathy-session-2709ee57a2e67431
title: Karpathy session 2709ee57a2e6
tags:
- karpathy
- session-learning
sources:
- resource: session:8473036d-258b-4673-9bf3-6e2ef1aa7169
generated:
  by: pk/1.11.0
  at: 2026-12-01T04:13:49.889229+00:00
created_at: 2026-12-01T04:13:49.889229+00:00
updated_at: 2026-12-01T04:13:49.889229+00:00
revision: 0
---

## Delta

PR [#6](https://github.com/GQAdonis/headscale/pull/6) is open. It adds `persist-credentials: false` to all five `actions/checkout` steps, three in `controlplane.yml` and two in `deploy-ssr.yml`. Neither workflow uses git credentials after checking out, so nothing else changes.

Both workflow files still parse; I checked that much locally. Whether `zizmor` now passes is for CI to show, and it hadn't reported yet.

Merging #6 starts another production deploy, because it touches `deploy-ssr.yml`. The code is the same, so tenant `test` just restarts, and that run will also confirm the deploy works without the persisted token.

The deploy started by merging #4 (run `46574056326`) was still queued when I last checked.

## Root Cause

No explicit root-cause section was captured; preserve this as a session record, not an inferred diagnosis.

## Corrective Actions

Review and promote only reusable findings.

## Session Metadata

- Harness: claude-code
- Session: 8473036d-258b-4673-9bf3-6e2ef1aa7169
- Captured: 2026-12-01T04:13:47.405327Z
- Project: /Volumes/T7/Projects/references/headscale/.claude/worktrees/sync-upstream

## Changed Paths

- No changed paths detected.
