---
type: SessionRecord
id: karpathy-session-cb674128897777ae
title: Karpathy session cb6741288977
tags:
- karpathy
- session-learning
sources:
- resource: session:dd379968-9ed7-4038-a5fc-7322f5c83239
generated:
  by: pk/1.11.0
  at: 2026-11-30T15:02:32.893463+00:00
created_at: 2026-11-30T15:02:32.893463+00:00
updated_at: 2026-11-30T15:02:32.893463+00:00
revision: 0
---

## Delta

Fixed in commit `0d699596` on `claude/routes-compat-race-af2f0b` (not pushed, no PR): the flake is a test-harness ordering defect, not a product bug.

**Reproduction rate (before the fix)**
- `routes-exit-offer-empty-grants`: 1 fail in 40 runs.
- `routes-exit-family-internet`: 1 fail in 40 runs.

**Root cause**
- `startCaptureClients` in `hscontrol/servertest/via_compat_test.go` advertised routes right after `servertest.NewClient`, which returns while the client's streaming map request may still be in flight.
- That request carries the Hostinfo the client held when the poll started, with no `RoutableIPs`. The server applies it on arrival in `serveLongPoll` (`hscontrol/poll.go:272`, `UpdateNodeFromMapRequest`).
- When it arrives after the advertisement, it withdraws the routes and nothing sends them again, so the exit node never offers its exit routes.
- Proof: holding the stream request 300 ms after the client reads its Hostinfo made both subtests fail every time (4 of 4).

The approval → NodeStore → batcher → SelfNode path is not at fault; no update is lost there.

**Fix**
- `startCaptureClients` now waits for every client's first netmap before advertising. The server applies a stream's request before it answers, so a client holding a netmap has no stale request in flight.
- New regression test `TestCaptureClientsAdvertiseOnOpenStreams` fails 5 of 5 without the fix.
- New harness option `servertest.WithLogHook` in `hscontrol/servertest/client.go`, which the regression test uses to hold the stream request back.

**Verification (with the fix)**
- Regression test: 100/100.
- `routes-exit-offer-empty-grants`: 100/100.
- `routes-exit-family-internet`: 100/100.
- Every other test using the helper (`TestRoutesMapCompat`, `TestACLMapCompat`, `TestViaGrantMapCompat`, `TestViaGrantSourceLossCompat`, `TestDisableIPv4PeersCompat`, `TestRoutesTailnetOverlapCompat`) passed once.
- Not run: `go test -race`, `golangci-lint`, and the full package or `./...` suite.

**Still open**
- The same unguarded advertise-after-`NewClient` pattern exists in `grants_test.go` (~line 1239), `via_ha_compat_test.go` (~line 131) and `routes_test.go` (~line 190). I did not change them, so they could flake the same way.
- My inference, not reproduced: a real tailscaled could hit the same ordering in a much narrower window, because the map protocol gives the server no way to order a stream request against a lite update.

A hand-over note is in the shared notes folder as `routes-compat-race.md`.

## Root Cause

No explicit root-cause section was captured; preserve this as a session record, not an inferred diagnosis.

## Corrective Actions

Review and promote only reusable findings.

## Session Metadata

- Harness: claude-code
- Session: dd379968-9ed7-4038-a5fc-7322f5c83239
- Captured: 2026-11-30T01:12:07.352956Z
- Project: /Volumes/T7/Projects/references/headscale/.claude/worktrees/routes-compat-race-af2f0b

## Changed Paths

- No changed paths detected.
