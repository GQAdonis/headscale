---
type: SessionRecord
id: karpathy-session-f2bf25f7f582bbe7
title: Karpathy session f2bf25f7f582
tags:
- karpathy
- session-learning
sources:
- resource: session:eb271aea-07f4-41c5-8fb1-08766dfe7135
generated:
  by: pk/1.11.0
  at: 2026-11-09T22:50:36.354814+00:00
created_at: 2026-11-09T22:50:36.354814+00:00
updated_at: 2026-11-09T22:50:36.354814+00:00
revision: 0
---

## Delta

**Build a control plane that manages headscale instances, one per tenant.** Don't fork headscale and don't write a new Go control server unless you hit limits that I don't think you will.

## Why a control plane fits best

Headscale's architecture assumes a single tailnet everywhere:

- **`State` and `NodeStore`** each hold one global snapshot of all nodes. Peer visibility, the mapper/batcher and policy evaluation all run over that one set.
- **There is one policy, one IP pool, one DNS/MagicDNS config, one DERP map and one OIDC config**, and they all come from a single config file.
- **The DB schema has no tenant column.** Adding one would affect nodes, users, credentials, routes, IP allocation and every query.

Running one process per tenant gives you real isolation with no code changes: separate database, separate keys, separate policy, and a separate failure domain. A headscale process is small (tens of MB idle), so hundreds of tenants per host is realistic. You also keep upstream releases and security fixes for free.

## What the control plane does

1. **Provisioning:** generate a config per tenant (`server_url`, IP prefixes, DNS base domain, OIDC client), create its database, start the process (systemd unit, container, or a k8s StatefulSet/operator), and create an admin API key.
2. **Routing:** use a reverse proxy that routes on hostname, e.g. `tenant-a.vpn.example.com` → instance A. Tailscale clients reach the control server over HTTP(S), including the `/ts2021` noise upgrade, so host-based routing works. Make sure the proxy passes WebSocket/upgrade connections through.
3. **Management:** call each instance's API (gRPC, or the Tailscale-compatible v2 API under `hscontrol/api/v2/`) for users, pre-auth keys, policy pushes and node listings. Your control plane becomes the multi-tenant API and fans calls out to the right instance.
4. **Shared infrastructure:**
   - **DERP:** run shared `derper` relays and point every tenant's DERP map at them. Relays only see encrypted traffic, so sharing them is safe.
   - **Postgres:** one Postgres server with a separate database per tenant works. SQLite per tenant is simpler.
5. **Lifecycle:** upgrades rolled out one tenant at a time, backups, metrics (each instance exposes `/metrics`), and suspend/delete.

## When the other options make sense

| Option | Choose it when | Cost |
|---|---|---|
| **Control plane over instances** | Almost always. Up to roughly a few thousand tenants. | Ops tooling only; the headscale code stays untouched. |
| **Add multi-tenancy to this repo** | You're willing to maintain a permanent fork. The project describes its scope as a single tailnet for personal use or small orgs, so treat an upstream merge as unlikely. | Very large: schema migration, scoping `State`/`NodeStore`/mapper/policy/IP allocation per tenant, and ongoing rebase pain. Bugs leaking data across tenants become a real risk. |
| **New Go project** | Tens of thousands of mostly idle tenants where per-process overhead dominates, or you want a different product entirely. | Largest: you reimplement the Tailscale control protocol, which headscale already tracks closely, including capability-version churn (`hscontrol/capver`). |

## Practical path

1. Start with a small Go service plus Postgres for tenant metadata, using the headscale gRPC client from `gen/` to manage instances.
2. Run instances as containers. On Kubernetes, an operator with a `Tenant` CRD that creates a StatefulSet, Service and Ingress per tenant fits naturally. Your existing GitOps/Kustomize setup could handle the per-tenant overlays.
3. Use shared DERP and wildcard TLS for `*.vpn.example.com`.
4. Revisit only if you measure per-instance overhead becoming a problem.

I can sketch the control-plane API and tenant lifecycle, or the k8s operator layout. Which do you want?

## Root Cause

No explicit root-cause section was captured; preserve this as a session record, not an inferred diagnosis.

## Corrective Actions

Review and promote only reusable findings.

## Session Metadata

- Harness: claude-code
- Session: eb271aea-07f4-41c5-8fb1-08766dfe7135
- Captured: 2026-11-09T22:50:35.122110Z
- Project: /Volumes/T7/Projects/references/headscale

## Changed Paths

- No changed paths detected.
