---
type: SessionRecord
id: karpathy-session-e34a7927675903ca
title: Karpathy session e34a79276759
tags:
- karpathy
- session-learning
sources:
- resource: session:eb271aea-07f4-41c5-8fb1-08766dfe7135
generated:
  by: pk/1.11.0
  at: 2026-11-11T07:06:38.460617+00:00
created_at: 2026-11-11T07:06:38.460617+00:00
updated_at: 2026-11-11T07:06:38.460617+00:00
revision: 0
---

## Delta

Change 3, `provision-tenant-headscale-instance`, is written and committed as `3ee1d956` (46 files). As with the rest, it isn't built or tested until the boundary run.

**What change 3 adds:**
- **Config:** each tenant's headscale config, generated from its address range and base domain.
- **Workload:** a pod for each tenant that passes the restricted pod-security profile, with its data on a persistent volume.
- **Admin key:** created by running `headscale apikeys create` inside the tenant's pod; the operator mints a new one if headscale rejects the stored key.
- **Tenant user and first pre-auth key:** created through `gen/client/v1`.
- **Network access:** the network-policy allowances headscale needs.
- **Metrics:** each tenant's metrics Service is labelled `tenant=<name>`.

**Your two decisions are recorded** in the change 3 design (`design.md`) and in `execution.md`:
- **Image:** e2e builds headscale from this tree. Every published headscale image, up to 0.29.7, still serves the old gRPC-gateway API; the HTTP `/api/v1` that our client uses only exists in this tree, ahead of 0.30.0. The worker had defaulted `--headscale-image` to 0.29.7, so the change 4 worker is making the flag required instead, with the dev overlay pointing at the image the harness builds.
- **Pre-auth keys:** a used key is kept; one that expired unused is replaced.

**Other points from change 3 for the threat model and the boundary run:**
- The operator can now list pods and open exec sessions anywhere in the cluster.
- If saving the Secret fails right after a key is minted, that unused key stays on the instance.
- On k3s, the default-deny ingress policy may block the kubelet's health probes; the boundary run will show it.
- The test fixtures were written by hand and need to be regenerated from real output at the boundary.

**In progress:** change 4, `route-tenant-hostnames`. The worker is writing:
- the shared Gateway, using the `/ts2021` setup from the documentation research: an HTTP/1.1-only listener and the upgrade allowed in `BackendTrafficPolicy`;
- the cert-manager issuers: a self-signed one for dev, and a DNS-01 template for production;
- the per-tenant HTTPRoute;
- the test manifests that prove `/ts2021` at the boundary;
- the image-flag fix.

**KBD status:** Execute is active. 3 of the 7 real changes are complete (the counter reads 4 of 8 because of the phantom change). Current task: `route-tenant-hostnames` task 1.

## Root Cause

No explicit root-cause section was captured; preserve this as a session record, not an inferred diagnosis.

## Corrective Actions

Review and promote only reusable findings.

## Session Metadata

- Harness: unknown
- Session: eb271aea-07f4-41c5-8fb1-08766dfe7135
- Captured: 2026-11-11T07:06:37.521756Z
- Project: /Volumes/T7/Projects/references/headscale

## Changed Paths

- AGENTS.md
- CLAUDE.md
- controlplane/api/v1alpha1/tenant_types.go
- controlplane/cmd/operator/main.go
- controlplane/cmd/operator/main_test.go
- controlplane/go.mod
- controlplane/go.sum
- controlplane/hack/check-deploy.sh
- controlplane/hack/check_rendered.py
- controlplane/internal/controller/instance.go
- controlplane/internal/controller/instance_fakes_test.go
- controlplane/internal/controller/instance_test.go
- controlplane/internal/controller/suite_envtest_test.go
- controlplane/internal/controller/tenant_controller.go
- controlplane/internal/testenv/testenv.go
- controlplane/internal/workload/networkpolicy.go
- controlplane/internal/workload/workload_test.go
- deploy/base/kustomization.yaml
- deploy/base/manager/deployment.yaml
- deploy/base/rbac/role.yaml
- deploy/overlays/dev/kustomization.yaml
- openspec/changes/provision-tenant-headscale-instance/design.md
- .agent-team/
- .agents/
- .codex/
- .kbd-orchestrator/
- .kimi-code/
- .opencode/
- .qwen/
- controlplane/hack/spike-ts2021/
- controlplane/internal/controller/route.go
- controlplane/internal/controller/route_envtest_test.go
- controlplane/internal/controller/route_test.go
- controlplane/internal/workload/httproute.go
- controlplane/internal/workload/httproute_test.go
- deploy/components/gateway-issuer-dev/
- deploy/components/gateway-issuer-prod/
- deploy/components/gateway/
- deploy/overlays/dev/operator-config.yaml
- deploy/overlays/prod-gateway/
