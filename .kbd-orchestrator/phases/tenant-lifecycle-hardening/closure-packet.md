# Closure packet — tenant-lifecycle-hardening

Disposition: **REFUSED_BLOCKED** (budget-exceeded(exceeded:timeMinutes(966>900,estimate)) ceilings={"timeMinutes":900,"toolCalls":2500,"repairAttempts":3,"noProgressLimit":3} source=self-reported by the lead. Through the first boundary (2026-11-14): 455 min and 1450 tool calls, as previously reported. Added since: 361 min of boundary re-runs measured from packet timelines and e2e start/finish times (20261114T232149Z 40, 20261114T235817Z 17, 20261115T001613Z 33, 20261115T005252Z 77, 20261115T161927Z 77, 20261130T001014Z 117 including the root re-run and isolation runs), plus an estimated 150 min of lead and subagent work on the final review, six fix commits, four confirmation rounds and reflection; and an estimated 450 tool calls. repairAttempts = highest number of boundary repair cycles for any scenario after a FAIL or INCONCLUSIVE (SEC-9 1, LC-1/LC-4 1, SEC-6 1). noProgress = repair cycles without progress (none).). This packet is a derived view of
the bound contract (sha256:1e70ab656e1d568feedd93f3c02d042e5db697e79f755f08711a0dcd9e0f487a) and
`boundary-results.json` (sha256:e217aca867e53b2a1b93a663f1075cfb501c44fd7ef22a5d489c08f4a3fb48af); the canonical KBD disposition is authoritative.

## What works, and for whom

- LC-1 — Delete quiesces and holds data
- LC-2 — Purge after grace releases everything
- LC-3 — Released prefixes are quarantined
- LC-4 — Suspend denies, resume restores
- LC-5 — Per-tenant upgrade rolls forward
- LC-6 — Purge with Postgres unreachable never half-releases
- LC-7 — Leader loss mid-purge releases exactly once
- LC-8 — Malformed ledger key never half-releases (L7)
- LC-9 — Grace clock cannot be shortened (L5)
- SEC-9 — Operator namespace deletion is confined
- SEC-10 — Nulled database stamp does not wedge purge (L3)
- SEC-11 — Cross-database grant does not block role drop (L4)
- SEC-12 — Non-allowlisted image override refused (L14)
- SEC-13 — Purge holds without the namespace-delete guard (L2, R-04)
- SEC-14 — Forged foreign stamp on own database does not wedge purge (R-01)
- SEC-15 — Peer-tenant database settings cannot block role drop (R-02, RR-01)
- DB-1 — ServiceMonitor keeps tenant targets (W-12)
- DB-2 — Gateway API discovered after start (D-02)
- DB-3 — CI workflow runs the module checks (D-03)
- REG-1 — Previous scenarios still pass

## Under which conditions

- environment: Kubernetes 1.35 with Gateway API (Envoy Gateway v1.9.3) and cert-manager v1.21.3; verified on k3d 5.9.0 / OrbStack
- environment: Operator-supplied PostgreSQL server (dev: in-cluster single instance)
- LC-1 real collaborator: k3d 5.9.0 (k3s 1.35)
- LC-1 real collaborator: kube-router NetworkPolicy
- LC-1 real collaborator: headscale built from this tree (two builds)
- LC-1 real collaborator: tailscale client image
- LC-1 real collaborator: Envoy Gateway v1.9.3
- LC-1 real collaborator: cert-manager v1.21.3
- LC-1 real collaborator: PostgreSQL
- LC-1 real collaborator: derper
- LC-2 real collaborator: k3d 5.9.0 (k3s 1.35)
- LC-2 real collaborator: kube-router NetworkPolicy
- LC-2 real collaborator: headscale built from this tree (two builds)
- LC-2 real collaborator: tailscale client image
- LC-2 real collaborator: Envoy Gateway v1.9.3
- LC-2 real collaborator: cert-manager v1.21.3
- LC-2 real collaborator: PostgreSQL
- LC-2 real collaborator: derper
- LC-3 real collaborator: k3d 5.9.0 (k3s 1.35)
- LC-3 real collaborator: kube-router NetworkPolicy
- LC-3 real collaborator: headscale built from this tree (two builds)
- LC-3 real collaborator: tailscale client image
- LC-3 real collaborator: Envoy Gateway v1.9.3
- LC-3 real collaborator: cert-manager v1.21.3
- LC-3 real collaborator: PostgreSQL
- LC-3 real collaborator: derper
- LC-4 real collaborator: k3d 5.9.0 (k3s 1.35)
- LC-4 real collaborator: kube-router NetworkPolicy
- LC-4 real collaborator: headscale built from this tree (two builds)
- LC-4 real collaborator: tailscale client image
- LC-4 real collaborator: Envoy Gateway v1.9.3
- LC-4 real collaborator: cert-manager v1.21.3
- LC-4 real collaborator: PostgreSQL
- LC-4 real collaborator: derper
- LC-5 real collaborator: k3d 5.9.0 (k3s 1.35)
- LC-5 real collaborator: kube-router NetworkPolicy
- LC-5 real collaborator: headscale built from this tree (two builds)
- LC-5 real collaborator: tailscale client image
- LC-5 real collaborator: Envoy Gateway v1.9.3
- LC-5 real collaborator: cert-manager v1.21.3
- LC-5 real collaborator: PostgreSQL
- LC-5 real collaborator: derper
- LC-6 real collaborator: k3d 5.9.0 (k3s 1.35)
- LC-6 real collaborator: kube-router NetworkPolicy
- LC-6 real collaborator: headscale built from this tree (two builds)
- LC-6 real collaborator: tailscale client image
- LC-6 real collaborator: Envoy Gateway v1.9.3
- LC-6 real collaborator: cert-manager v1.21.3
- LC-6 real collaborator: PostgreSQL
- LC-6 real collaborator: derper
- LC-7 real collaborator: k3d 5.9.0 (k3s 1.35)
- LC-7 real collaborator: kube-router NetworkPolicy
- LC-7 real collaborator: headscale built from this tree (two builds)
- LC-7 real collaborator: tailscale client image
- LC-7 real collaborator: Envoy Gateway v1.9.3
- LC-7 real collaborator: cert-manager v1.21.3
- LC-7 real collaborator: PostgreSQL
- LC-7 real collaborator: derper
- LC-8 real collaborator: k3d 5.9.0 (k3s 1.35)
- LC-8 real collaborator: kube-router NetworkPolicy
- LC-8 real collaborator: headscale built from this tree (two builds)
- LC-8 real collaborator: tailscale client image
- LC-8 real collaborator: Envoy Gateway v1.9.3
- LC-8 real collaborator: cert-manager v1.21.3
- LC-8 real collaborator: PostgreSQL
- LC-8 real collaborator: derper
- LC-9 real collaborator: k3d 5.9.0 (k3s 1.35)
- LC-9 real collaborator: kube-router NetworkPolicy
- LC-9 real collaborator: headscale built from this tree (two builds)
- LC-9 real collaborator: tailscale client image
- LC-9 real collaborator: Envoy Gateway v1.9.3
- LC-9 real collaborator: cert-manager v1.21.3
- LC-9 real collaborator: PostgreSQL
- LC-9 real collaborator: derper
- SEC-9 real collaborator: k3d 5.9.0 (k3s 1.35)
- SEC-9 real collaborator: kube-router NetworkPolicy
- SEC-9 real collaborator: headscale built from this tree (two builds)
- SEC-9 real collaborator: tailscale client image
- SEC-9 real collaborator: Envoy Gateway v1.9.3
- SEC-9 real collaborator: cert-manager v1.21.3
- SEC-9 real collaborator: PostgreSQL
- SEC-9 real collaborator: derper
- SEC-10 real collaborator: k3d 5.9.0 (k3s 1.35)
- SEC-10 real collaborator: kube-router NetworkPolicy
- SEC-10 real collaborator: headscale built from this tree (two builds)
- SEC-10 real collaborator: tailscale client image
- SEC-10 real collaborator: Envoy Gateway v1.9.3
- SEC-10 real collaborator: cert-manager v1.21.3
- SEC-10 real collaborator: PostgreSQL
- SEC-10 real collaborator: derper
- SEC-11 real collaborator: k3d 5.9.0 (k3s 1.35)
- SEC-11 real collaborator: kube-router NetworkPolicy
- SEC-11 real collaborator: headscale built from this tree (two builds)
- SEC-11 real collaborator: tailscale client image
- SEC-11 real collaborator: Envoy Gateway v1.9.3
- SEC-11 real collaborator: cert-manager v1.21.3
- SEC-11 real collaborator: PostgreSQL
- SEC-11 real collaborator: derper
- SEC-12 real collaborator: k3d 5.9.0 (k3s 1.35)
- SEC-12 real collaborator: kube-router NetworkPolicy
- SEC-12 real collaborator: headscale built from this tree (two builds)
- SEC-12 real collaborator: tailscale client image
- SEC-12 real collaborator: Envoy Gateway v1.9.3
- SEC-12 real collaborator: cert-manager v1.21.3
- SEC-12 real collaborator: PostgreSQL
- SEC-12 real collaborator: derper
- SEC-13 real collaborator: k3d 5.9.0 (k3s 1.35)
- SEC-13 real collaborator: kube-router NetworkPolicy
- SEC-13 real collaborator: headscale built from this tree (two builds)
- SEC-13 real collaborator: tailscale client image
- SEC-13 real collaborator: Envoy Gateway v1.9.3
- SEC-13 real collaborator: cert-manager v1.21.3
- SEC-13 real collaborator: PostgreSQL
- SEC-13 real collaborator: derper
- SEC-14 real collaborator: k3d 5.9.0 (k3s 1.35)
- SEC-14 real collaborator: kube-router NetworkPolicy
- SEC-14 real collaborator: headscale built from this tree (two builds)
- SEC-14 real collaborator: tailscale client image
- SEC-14 real collaborator: Envoy Gateway v1.9.3
- SEC-14 real collaborator: cert-manager v1.21.3
- SEC-14 real collaborator: PostgreSQL
- SEC-14 real collaborator: derper
- SEC-15 real collaborator: k3d 5.9.0 (k3s 1.35)
- SEC-15 real collaborator: kube-router NetworkPolicy
- SEC-15 real collaborator: headscale built from this tree (two builds)
- SEC-15 real collaborator: tailscale client image
- SEC-15 real collaborator: Envoy Gateway v1.9.3
- SEC-15 real collaborator: cert-manager v1.21.3
- SEC-15 real collaborator: PostgreSQL
- SEC-15 real collaborator: derper
- DB-1 real collaborator: kustomize
- DB-1 real collaborator: Prometheus Operator ServiceMonitor schema
- DB-2 real collaborator: envtest kube-apiserver 1.35
- DB-2 real collaborator: Gateway API CRDs v1
- DB-3 real collaborator: actionlint
- REG-1 real collaborator: k3d 5.9.0 (k3s 1.35)
- REG-1 real collaborator: kube-router NetworkPolicy
- REG-1 real collaborator: headscale built from this tree (two builds)
- REG-1 real collaborator: tailscale client image
- REG-1 real collaborator: Envoy Gateway v1.9.3
- REG-1 real collaborator: cert-manager v1.21.3
- REG-1 real collaborator: PostgreSQL
- REG-1 real collaborator: derper

## Limits

- unknown: Whether tscli can be installed on the boundary machine (D-07; blocks tests-pass)
- unknown: Exact tscli version pinned by flake.lock nixpkgs
- unknown: Whether a push for a GitHub CI run will be authorized (DB-3 CI run NOT_EXERCISED otherwise)

## What remains

- nothing: every scenario passed

## Evidence references

- candidate: not recorded in boundary-results.json
- venue: not recorded

References are reported as recorded. They change no verdict and no disposition.

## Pre-authorization runner artifacts

- no runnerOutputGlobs declared in the contract; scan not possible

This scan is passive evidence (VLBV 04, 10): it reports and never blocks.

## Closure states

| State | Value |
|---|---|
| Implementation complete | false |
| Behavior accepted | false |
| Release eligible | false |
| Release authorized | false (a separate owner decision) |

Method: VLBV.
Executed by: not recorded in boundary-results.json.
