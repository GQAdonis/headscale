---
type: SessionRecord
id: karpathy-session-f468cc40fc5c068f
title: Karpathy session f468cc40fc5c
tags:
- karpathy
- session-learning
sources:
- resource: session:8473036d-258b-4673-9bf3-6e2ef1aa7169
generated:
  by: pk/1.11.0
  at: 2026-12-01T01:47:03.682907+00:00
created_at: 2026-12-01T01:47:03.682907+00:00
updated_at: 2026-12-01T01:47:03.682907+00:00
revision: 0
---

## Delta

The manual is written: [docs/multi-tenancy/manual.md](docs/multi-tenancy/manual.md). I also linked it from the section index and added it to the docs navigation in `mkdocs.yml`. I did not build the docs site or run the formatter over it, and nothing is committed.

It covers, in order:

- **What changed and why:** what each change gives you (one headscale per tenant, separate address ranges, per-tenant hostnames, automatic keys, the shared relay, the lifecycle, the guard rails) and what stays the same.
- **Creating a tenant** and confirming it answers from outside the cluster.
- **Connecting devices:** reading the first key, minting more (single-use, reusable, ephemeral), joining on each platform, and checking the result.
- **Reaching endpoints behind a device:** subnet routers and exit nodes, including the route-approval call.
- **Many tenants, many devices:** which setup to use for which goal, including one laptop used with two tenants.
- **Operating a tenant:** remove a device, suspend, upgrade, delete, back up.
- **The production install:** the `ssr` values, how the deploy workflow behaves, and its caveats.
- **What has been verified** and what has not.

Three things I found while writing it that you should know:

- **No access control inside a tenant.** Each tenant's headscale is set up with no policy, so every device in a tenant can reach every other, and the policy cannot be set through the API. The existing Limitations page says the API manages policy, which is wrong for this setup; I left that page alone. The manual tells readers to separate groups by tenant.
- **Every deploy restarts all tenants.** Each workflow run builds a new headscale image, so every tenant without its own pinned image restarts at once.
- **Eight tenant names are unreachable on `ssr`** because other applications own those hostnames on the shared gateway (`ssr`, `uar`, `bossfang` and five others, listed in the manual).

The sections on subnet routes, exit nodes, reusable and ephemeral keys, and switching between tenants are not from a recorded run. I checked the API paths and field names against the source, but those flows have not been exercised on this install; the manual says so.

Should I commit the manual on this branch, or not yet?

## Root Cause

No explicit root-cause section was captured; preserve this as a session record, not an inferred diagnosis.

## Corrective Actions

Review and promote only reusable findings.

## Session Metadata

- Harness: claude-code
- Session: 8473036d-258b-4673-9bf3-6e2ef1aa7169
- Captured: 2026-12-01T01:47:00.584390Z
- Project: /Volumes/T7/Projects/references/headscale

## Changed Paths

- AGENTS.md
- CLAUDE.md
- docs/multi-tenancy/index.md
- mkdocs.yml
- .agent-team/
- .agents/
- .codex/
- .kbd-orchestrator/
- .kimi-code/
- .opencode/
- .qwen/
- .refiner/
- docs/multi-tenancy/manual.md
