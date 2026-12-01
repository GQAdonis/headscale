---
type: SessionRecord
id: karpathy-session-a2b52793640c3030
title: Karpathy session a2b52793640c
tags:
- karpathy
- session-learning
sources:
- resource: session:eb271aea-07f4-41c5-8fb1-08766dfe7135
generated:
  by: pk/1.11.0
  at: 2026-11-08T10:20:08.926439+00:00
created_at: 2026-11-08T10:20:08.926439+00:00
updated_at: 2026-11-08T10:20:08.926439+00:00
revision: 0
---

## Delta

**No.** Headscale runs exactly one tailnet per instance. It is not multi-tenant.

What the repo says:

- **README.md:43** and **docs/about/faq.md:9** describe it as an implementation of the Tailscale control server that serves "a single Tailscale network (tailnet), suitable for a personal use, or a small open-source organisation".
- **`hscontrol/api/v2/users.go:18`**: "Headscale models none of type/role/status and has a single tailnet". The Tailscale-compatible API hard-codes `singleTailnetID = "1"`, and every user is a plain `member`.

**Where "tenancy" sort of shows up:**

- **Users** are the closest thing to tenants, but they are not isolated from each other. They all share one IP space, one DERP map, one DNS/MagicDNS config and one policy file. Isolation between users comes only from ACLs, for example `autogroup:self` or per-user rules in `hscontrol/policy/v2/`.
- **Tags vs. users**: each node is owned either by tags or by a user (see AGENTS.md "Tags-as-Identity"). That decides who owns a node inside the tailnet, not which tenant it belongs to.
- Nothing scopes the core tables to a tenant. Nodes, users and pre-auth keys have no tailnet or org column, and `State` and `NodeStore` hold one global snapshot.

**If you need multi-tenancy:**

1. **One headscale instance per tenant.** This is the supported pattern: separate process, database, config and domain for each tenant. A reverse proxy or orchestrator can route by hostname.
2. **One instance with users as soft tenants, isolated by ACL policy.** This is cheap, but tenants share the policy file, the IP pool and the DNS settings, and one admin controls everything. It is not real isolation.
3. **Fork it and add a tenant ID.** This is a large change touching the DB schema, `State`, `NodeStore`, the mapper, IP allocation, policy evaluation and the API, and it moves you away from upstream.

If you're weighing these for a specific deployment, I can go into more detail on any of them.

## Root Cause

No explicit root-cause section was captured; preserve this as a session record, not an inferred diagnosis.

## Corrective Actions

Review and promote only reusable findings.

## Session Metadata

- Harness: claude-code
- Session: eb271aea-07f4-41c5-8fb1-08766dfe7135
- Captured: 2026-11-08T10:19:57.744012Z
- Project: /Volumes/T7/Projects/references/headscale

## Changed Paths

- No changed paths detected.
