---
type: SessionRecord
id: karpathy-session-98b26e5848c24d26
title: Karpathy session 98b26e5848c2
tags:
- karpathy
- session-learning
sources:
- resource: session:8473036d-258b-4673-9bf3-6e2ef1aa7169
generated:
  by: pk/1.11.0
  at: 2026-12-01T02:24:10.240723+00:00
created_at: 2026-12-01T02:24:10.240723+00:00
updated_at: 2026-12-01T02:24:10.240723+00:00
revision: 0
---

## Delta

The skills side is fully written: 17 skills, 8 commands, the three shared scripts, manifests for Claude Code and Codex, the OpenCode installer, the README, listing text, docs page and CI workflow. Nothing has been run yet.

The MCP server is still being written in the background. When it finishes I will run all the checks once (validation, plugin installs, read-only calls against tenant `test`, the Go build and tests), fix what fails, have it reviewed, and commit.

One change from the plan: the MCP registration is its own small third plugin, `headscale-mcp`, instead of being bundled into the other two. Bundled, everyone without the binary installed would see a failed MCP server on every start.

## Root Cause

No explicit root-cause section was captured; preserve this as a session record, not an inferred diagnosis.

## Corrective Actions

Review and promote only reusable findings.

## Session Metadata

- Harness: claude-code
- Session: 8473036d-258b-4673-9bf3-6e2ef1aa7169
- Captured: 2026-12-01T02:24:03.481556Z
- Project: /Volumes/T7/Projects/references/headscale

## Changed Paths

- No changed paths detected.
