---
type: SessionRecord
id: karpathy-session-ea656757c02459b9
title: Karpathy session ea656757c024
tags:
- karpathy
- session-learning
sources:
- resource: session:8473036d-258b-4673-9bf3-6e2ef1aa7169
generated:
  by: pk/1.11.0
  at: 2026-11-30T15:02:41.823794+00:00
created_at: 2026-11-30T15:02:41.823794+00:00
updated_at: 2026-11-30T15:02:41.823794+00:00
revision: 0
---

## Delta

This Mac is joined to the `test` tenant and connected to the shared relay, but as a user-level daemon rather than a system-wide install, so other apps on the Mac can't use the tailnet yet.

**Why user-level:** the Homebrew `tailscale` CLI is installed here but no system daemon was running, and starting one needs your administrator password. I started `tailscaled` in userspace mode instead, with its state in `~/.config/headscale/ts`. It keeps running in the background of this session and stops when the session ends.

**Verified:**

| Where | Result |
|---|---|
| Client | State `Running`, online, addresses `100.64.0.1` and `fd7a:115c:a1e0:1::1`, name `traviss-macbook-pro-4.test.ts.prometheusags.ai` |
| Tenant server | `headscale nodes list` shows this Mac as node 1 under user `test` with the same addresses |
| Relay | Client established a connection to `derp.prometheusags.ai`; the only region offered is the shared one, at 27.7 ms |
| STUN | Relay returned this Mac's public address |

**Things to know:**
- **Two wrong starts:** the first daemon failed on a socket path too long for macOS, and my first join attempt used the Secret's `login-server` field instead of `preauth-key`, which the server rejected as an invalid key. Neither left anything behind.
- **Pre-auth key:** it was written to a private temporary file for the join and deleted straight after; it was never displayed.
- **IPv6 to the relay fails:** `derp.prometheusags.ai` has no AAAA record and the relay has no IPv6 address. IPv4 works, so this only matters for IPv6-only networks.
- **Single relay region:** the client warns that one region is a single point of failure. That is the current design.
- **Not tested:** traffic between two devices, since only one device has joined, and the relay refusing a device that is not in any tenant.

For a system-wide join, start the system daemon yourself:

```bash
sudo brew services start tailscale
```

Then tell me and I'll stop the user-level daemon, remove its node from the tenant and join through the system one.

## Root Cause

No explicit root-cause section was captured; preserve this as a session record, not an inferred diagnosis.

## Corrective Actions

Review and promote only reusable findings.

## Session Metadata

- Harness: claude-code
- Session: 8473036d-258b-4673-9bf3-6e2ef1aa7169
- Captured: 2026-11-30T14:47:40.286491Z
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
