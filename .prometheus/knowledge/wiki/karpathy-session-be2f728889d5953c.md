---
type: SessionRecord
id: karpathy-session-be2f728889d5953c
title: Karpathy session be2f728889d5
tags:
- karpathy
- session-learning
sources:
- resource: session:eb271aea-07f4-41c5-8fb1-08766dfe7135
generated:
  by: pk/1.11.0
  at: 2026-11-12T12:14:50.455849+00:00
created_at: 2026-11-12T12:14:50.455849+00:00
updated_at: 2026-11-12T12:14:50.455849+00:00
revision: 0
---

## Delta

Security remediation (task 6.5) is now running, with your decisions applied.

**The 6.4 security review** is saved to `.agent-team/findings/security/review-6.4.md`. Re-checked against the current code, every finding on your fix list (B1, H1–H3, M1–M7) still holds, and B1 is worse than first described. The review also corrected two earlier claims:
- **M2:** the real risk isn't tenant enumeration but "template1 poisoning". On Postgres 14 or older, a tenant could plant objects in the shared template that get copied into every later tenant's database.
- **L5:** one debug page (`/debug/statsviz`) is reachable from any pod allowed onto the metrics port. It shows runtime stats only, so it stays LOW.

**New findings from the review, and what happens to each:**
- **N3 (high):** the harness can't produce the evidence certification needs. Nothing proved that NetworkPolicy is actually enforced, and your acceptance of A5 depends on that. As you approved, I added eight boundary checks, SC-1 to SC-8 (labelled SEC-1 to SEC-8 in the contract):
  1. network-policy enforcement
  2. operator permissions limited to tenant namespaces
  3. tenant identity can't be claimed by label
  4. debug endpoints
  5. admin keys while Postgres is down
  6. a `/verify` flood
  7. Postgres connection limits
  8. a secret scan of the evidence

  I signed the contract amendment with `~/.ssh/id_ed25519` as you authorized, and the signature verified. The new contract (digest `2d31e402`) is bound, the VLBV method decision now points at it, and the readiness gate reports READY.
- **N1, N4, N7 (medium):** added to the fix list, as you chose.

**One adjustment of mine:** the H2 fix proposed briefly caching deny answers. The pinned spec forbids caching denies, and requires a newly registered node to be admitted straight away. So I dropped that one piece and kept the rest: a per-address rate limit, a cluster-wide cap on concurrent checks, randomized tenant order, connection limits on the derper, and two operator replicas. This is recorded in `execution.md`.

**In progress:** two workers on separate directories, so they can't touch the same files.
- **Operator and deploy fixes:**
  - the operator's permissions cut down to what tenant namespaces need;
  - tenant identity checks on namespaces and routes;
  - limits on `/verify` floods;
  - per-tenant Postgres connection limits;
  - admin keys: no new key minted while the database is down, and replaced keys expired;
  - lockdown of the operator's own namespace;
  - response-size limits and timeouts for calls to tenants.
- **Harness fixes:** evidence redaction and the final secret scan, the image registry bound to localhost with digest cross-checks, non-root test pods, and the eight new checks.

**KBD status:** Execute is active. 5 of the 7 real changes are complete (the counter reads 6 of 8 because of the phantom change). Current task: `tenant-isolation-acceptance` task 5 (remediation).

## Root Cause

No explicit root-cause section was captured; preserve this as a session record, not an inferred diagnosis.

## Corrective Actions

Review and promote only reusable findings.

## Session Metadata

- Harness: unknown
- Session: eb271aea-07f4-41c5-8fb1-08766dfe7135
- Captured: 2026-11-12T12:14:49.748765Z
- Project: /Volumes/T7/Projects/references/headscale

## Changed Paths

- AGENTS.md
- CLAUDE.md
- controlplane/Makefile
- controlplane/api/v1alpha1/tenant_types.go
- controlplane/cmd/operator/main.go
- controlplane/cmd/operator/main_test.go
- controlplane/go.mod
- controlplane/hack/check-deploy.sh
- controlplane/hack/check_rendered.py
- controlplane/hack/e2e/README.md
- controlplane/hack/e2e/assert/main.go
- controlplane/hack/e2e/assert/main_test.go
- controlplane/hack/e2e/lib/bringup.sh
- controlplane/hack/e2e/lib/common.sh
- controlplane/hack/e2e/lib/scenarios.sh
- controlplane/hack/e2e/manifests/client.yaml
- controlplane/hack/e2e/manifests/harness.yaml
- controlplane/hack/e2e/manifests/sc6-probe.yaml
- controlplane/hack/e2e/run.sh
- controlplane/hack/spike-ts2021/run.sh
- controlplane/internal/controller/adminkey.go
- controlplane/internal/controller/database.go
- controlplane/internal/controller/database_test.go
- controlplane/internal/controller/instance.go
- controlplane/internal/controller/instance_fakes_test.go
- controlplane/internal/controller/preauth.go
- controlplane/internal/controller/route.go
- controlplane/internal/controller/stages.go
- controlplane/internal/controller/tenant_controller.go
- controlplane/internal/controller/tenant_controller_test.go
- controlplane/internal/fakeheadscale/fakeheadscale.go
- controlplane/internal/headscaleapi/client.go
- controlplane/internal/headscaleapi/client_test.go
- controlplane/internal/hsconfig/config.go
- controlplane/internal/hsconfig/config_test.go
- controlplane/internal/hsconfig/testdata/alpha-config.golden.yaml
- controlplane/internal/pgprovision/admin.go
- controlplane/internal/pgprovision/admin_test.go
- controlplane/internal/pgprovision/integration_test.go
- controlplane/internal/pgprovision/provisioner.go
