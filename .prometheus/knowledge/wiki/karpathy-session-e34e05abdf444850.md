---
type: SessionRecord
id: karpathy-session-e34e05abdf444850
title: Karpathy session e34e05abdf44
tags:
- karpathy
- session-learning
sources:
- resource: session:8473036d-258b-4673-9bf3-6e2ef1aa7169
generated:
  by: pk/1.11.0
  at: 2026-12-01T11:09:45.095446+00:00
created_at: 2026-12-01T11:09:45.095446+00:00
updated_at: 2026-12-01T11:09:45.095446+00:00
revision: 0
---

## Delta

I deleted the fork's merged branches on this machine and on origin. Before deleting, I checked that every commit on them is already in `main`.

- **On both:** `ci/checkout-no-credentials`, `ci/pin-fork-actions`, `claude/agent-skills`, `deploy/ssr-production`, `docs/fork-changes`, `docs/limit-fork-ci`, `sync/upstream-2026-11-30` and `tlh/tenant-lifecycle-hardening`.
- **Only on this machine:** `claude/xenodochial-williamson-c6dc2e` (the archived side session's branch) and `mtcp/multi-tenant-control-plane`.

`sync/upstream-2026-11-30` had one commit that isn't in `main` as itself, but `git cherry` confirmed the same change is there through PR #4. This machine's `deploy/ssr-production` also pointed at `02be8719`, the commit whose files contain an email address. That commit was already part of `main`, so deleting the branch doesn't remove it.

To get there I had to change a few other things:
- **Your checkout:** it was on `docs/fork-changes`, so I moved it to `main`, now at `a5b99347`. The two uncommitted wiki edits, `index.md` and `log.md`, came along unchanged.
- **Leftover worktrees:** the two remaining worktrees, `sync-upstream` and the side session's, held two of these branches, so I removed them. Their only uncommitted changes were session notes and generated wiki files. I copied their five `karpathy-session-*.md` notes into the main checkout's wiki first and dropped the rest.

`main` is now the only local branch. The fork's own branches are gone from origin, but about 80 branches inherited from upstream are still there, and I left those alone.

## Root Cause

No explicit root-cause section was captured; preserve this as a session record, not an inferred diagnosis.

## Corrective Actions

Review and promote only reusable findings.

## Session Metadata

- Harness: claude-code
- Session: 8473036d-258b-4673-9bf3-6e2ef1aa7169
- Captured: 2026-12-01T11:09:40.569983Z
- Project: /Volumes/T7/Projects/references/headscale

## Changed Paths

- No changed paths detected.
