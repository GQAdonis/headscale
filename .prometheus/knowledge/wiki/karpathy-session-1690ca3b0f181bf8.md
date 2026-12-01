---
type: SessionRecord
id: karpathy-session-1690ca3b0f181bf8
title: Karpathy session 1690ca3b0f18
tags:
- karpathy
- session-learning
sources:
- resource: session:8473036d-258b-4673-9bf3-6e2ef1aa7169
generated:
  by: pk/1.11.0
  at: 2026-11-30T15:43:02.778708+00:00
created_at: 2026-11-30T15:43:02.778708+00:00
updated_at: 2026-11-30T15:43:02.778708+00:00
revision: 0
---

## Delta

Yes. IPv4 is working on this device now, and nothing needs to change to use it.

- **Addresses:** every device gets an IPv4 tailnet address (this Mac is `100.64.0.2`), and MagicDNS names resolve to it, so connecting by name uses IPv4.
- **Control and relay:** the tenant's server and the relay are reached over IPv4 only; neither has an IPv6 address.
- **IPv6:** each device still gets an IPv6 tailnet address alongside, and that is the one that failed my self-connect test. Leaving it unused costs nothing.

If you want IPv6 addresses gone entirely, that is a product change: the operator allocates both a `/22` and a `/64` per tenant, and the tenant's headscale config would need to carry only the IPv4 prefix. I'd hold off until a second device shows whether IPv6 between devices is actually broken, since the failure so far is only a device connecting to itself.

## Root Cause

No explicit root-cause section was captured; preserve this as a session record, not an inferred diagnosis.

## Corrective Actions

Review and promote only reusable findings.

## Session Metadata

- Harness: claude-code
- Session: 8473036d-258b-4673-9bf3-6e2ef1aa7169
- Captured: 2026-11-30T15:43:00.574225Z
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
- .refiner/
