---
type: SessionRecord
id: karpathy-session-fbbb4b2f808190f4
title: Karpathy session fbbb4b2f8081
tags:
- karpathy
- session-learning
sources:
- resource: session:8473036d-258b-4673-9bf3-6e2ef1aa7169
generated:
  by: pk/1.11.0
  at: 2026-12-01T04:12:41.689272+00:00
created_at: 2026-12-01T04:12:41.689272+00:00
updated_at: 2026-12-01T04:12:41.689272+00:00
revision: 0
---

## Delta

PR #4 is merged into `main` (merge commit `3d3fda34`), and I confirmed `main` contains its final commit.

The merge started production deploy run `46574056326`, which was still queued when I last checked. This deploy is also the first real test of the deploy workflow with the newly pinned actions, so check it finishes green. The code it deploys is the same as the last deploy, so tenant `test` just restarts.

Effect on the checks:
- **`actions-lock` now passes.**
- **`zizmor` still fails, on a different finding.** The fork's five `actions/checkout` steps in `controlplane.yml` and `deploy-ssr.yml` leave the GitHub token in the checkout. Upstream's workflows set `persist-credentials: false`, and neither fork workflow needs the token after checkout. It's a five-line change, and merging it would trigger another deploy, since it touches `deploy-ssr.yml`.
- **The other failing checks are unchanged:** the four Nix Go checks and `formatting`, plus `build, vet, test` from the fork's `controlplane.yml`. All already failed on `main`.

PR #5 needed no update: now that #4 is in `main`, its commit no longer shows in #5's diff.

Should I make that `persist-credentials` fix as a small separate PR?

## Root Cause

No explicit root-cause section was captured; preserve this as a session record, not an inferred diagnosis.

## Corrective Actions

Review and promote only reusable findings.

## Session Metadata

- Harness: claude-code
- Session: 8473036d-258b-4673-9bf3-6e2ef1aa7169
- Captured: 2026-12-01T04:12:39.436692Z
- Project: /Volumes/T7/Projects/references/headscale

## Changed Paths

- No changed paths detected.
