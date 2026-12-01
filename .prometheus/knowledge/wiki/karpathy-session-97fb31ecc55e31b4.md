---
type: SessionRecord
id: karpathy-session-97fb31ecc55e31b4
title: Karpathy session 97fb31ecc55e
tags:
- karpathy
- session-learning
sources:
- resource: session:eb271aea-07f4-41c5-8fb1-08766dfe7135
generated:
  by: pk/1.11.0
  at: 2026-11-14T17:20:31.026633+00:00
created_at: 2026-11-14T17:20:31.026633+00:00
updated_at: 2026-11-14T17:20:31.026633+00:00
revision: 0
---

## Delta

As predicted, the derper keeps one connection to `/verify`, so every probe reached one operator replica (`9hr85`) and the other was never primed. The answer after the delete came from that same primed replica, a deny with reason `tenant_deleting`. That's exactly what the oracle needs to prove. But the contract's LC-1 oracle requires every replica to be primed, so under it the result is INCONCLUSIVE.

The sound condition is narrower: the replica that answers after the transition must have admitted the key earlier. I'll wait for the rest of this run before changing anything, so all findings go into one fix.

## Root Cause

No explicit root-cause section was captured; preserve this as a session record, not an inferred diagnosis.

## Corrective Actions

Review and promote only reusable findings.

## Session Metadata

- Harness: claude-code
- Session: eb271aea-07f4-41c5-8fb1-08766dfe7135
- Captured: 2026-11-14T17:20:21.238748Z
- Project: /Volumes/T7/Projects/references/headscale

## Changed Paths

- No changed paths detected.
