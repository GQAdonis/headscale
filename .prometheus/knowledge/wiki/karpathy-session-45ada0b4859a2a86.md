---
type: SessionRecord
id: karpathy-session-45ada0b4859a2a86
title: Karpathy session 45ada0b4859a
tags:
- karpathy
- session-learning
sources:
- resource: session:6653ff2e-2ee6-42f1-b1c3-be7a2beb69d9
generated:
  by: pk/1.11.0
  at: 2026-12-01T04:39:45.907750+00:00
created_at: 2026-12-01T04:39:45.907750+00:00
updated_at: 2026-12-01T04:39:45.907750+00:00
revision: 0
---

## Delta

I disabled eight upstream workflows in GQAdonis/headscale's Actions settings, as you approved, and opened [GQAdonis/headscale#8](https://github.com/GQAdonis/headscale/pull/8) to document it. It is not merged. Merging it does not trigger `deploy-ssr.yml`, because it only changes `docs/multi-tenancy/install.md`, which is outside that workflow's paths. The PR says so.

**Disabled** (setting only, no workflow files touched, so upstream syncs won't conflict and the workflows stay off):
- `integration`, which ran 184 jobs and about 495 runner-minutes per run
- `integration-android`
- `Check integration tests workflow`
- `Nix Flake Checks`
- `NixOS Module Tests`
- `tailscale-action integration`
- `Deploy docs`
- `Vouch - Check PR`, which auto-closes PRs from authors not on upstream's vouch list

**Still running:**
- **Fork workflows:** `Build`, `Server Tests`, `Check Generated Files`, `Release checks` and `Test documentation build`, plus all three of the fork's own workflows.
- **Upstream's scheduled and issue workflows:** these stay enabled but skip outside `juanfont/headscale`.

A push to `main` should now use about 14 jobs, under the account's 20, so the deploy starts without queuing. That's my count from the workflow files; I haven't yet seen a deploy start promptly.

**Doc changes:** a new "Upstream workflows disabled in the fork" subsection under "Continuous integration" covers:
- which workflows are off and why
- what still runs
- how to run the integration suite for a sync or a core change: locally with `cmd/hi`, or enable it, re-run, then disable it again
- not merging while a PR's runs are still going, since merging doesn't cancel them

The "Known failing checks" table now notes that five of its checks (`build`, `gotest`, `gorace`, `golangci-lint`, `formatting`) belong to the disabled `Nix Flake Checks`.

Also note:
- **Runs already started keep going.** Disabling doesn't stop them; about 10 runs were in progress and 10 queued when I made the change, and I didn't cancel any.
- **`zizmor` no longer runs in CI.** It was a `Nix Flake Checks` job and now runs only in the pre-commit hooks.
- **Formatting wasn't checked locally.** mdformat and treefmt aren't installed outside the nix dev shell, so the PR's formatting check will be the first test of the new section.
- **The PR's checks are still pending.**

## Root Cause

No explicit root-cause section was captured; preserve this as a session record, not an inferred diagnosis.

## Corrective Actions

Review and promote only reusable findings.

## Session Metadata

- Harness: claude-code
- Session: 6653ff2e-2ee6-42f1-b1c3-be7a2beb69d9
- Captured: 2026-12-01T04:39:43.053357Z
- Project: /Volumes/T7/Projects/references/headscale/.claude/worktrees/xenodochial-williamson-c6dc2e

## Changed Paths

- No changed paths detected.
