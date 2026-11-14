# Design: extend-tenant-lifecycle-api

## Context

See proposal.md.
- `api/v1alpha1/tenant_types.go` already defines the condition `Deleting` and the reason `DeletionNotSupported`. Change 3 retires that reason.
- The operator-wide `--headscale-image` is required and digest-pinned. `workload.ValidateImage` already enforces the digest form for that flag.

## Goals / Non-Goals

**Goals:**
- An API surface that expresses the operator decisions exactly.
- Admission rejects any image that is not digest-pinned.
- Flags are validated at startup.

**Non-Goals:**
- Suspend, delete and upgrade behavior (changes 3–5).
- Per-tenant grace or quarantine overrides: both are operator-wide flags only.
- An immediate-purge field. Immediate purge is not requested; removing the finalizer by hand stays the documented emergency path.

## Decisions

1. **`spec.suspend`** is a non-pointer `bool` with `+kubebuilder:default=false`. Absent and `false` mean the same thing.
2. **`spec.headscaleImage`** is an optional string. A CEL `x-kubernetes-validations` rule matches `^[^@\s]+(:[^@\s/]+)?@sha256:[a-f0-9]{64}$`, and its message names the required form.
   - **Not checked at admission:** whether the repository exists. That stays with the kubelet pull.
   - **Defense in depth:** `workload.ValidateImage` re-checks the same form at reconcile time (change 5).
   - **Rejected:** a separate validating webhook. CEL is enough, and adds no new admission component.
3. **Status additions:**
   - `purgeAfter` (`metav1.Time`, optional);
   - `headscaleImage` (string, optional, observed image only);
   - condition type `Suspended`;
   - reasons `GracePeriod`, `Purging`, `PurgeFailed` (on `Deleting`) and `Suspended` (on `Ready` and `Suspended`).

   All are additive. The existing condition and reason constants are kept.
4. **Flags.** Both are parsed with the same duration parser as `--api-key-expiration`, which accepts the `d` unit.
   - `--deletion-grace-period` rejects values ≤ 0, so a deleted tenant always gets a grace window.
   - `--prefix-quarantine` rejects values < 0 and accepts 0. Quarantine 0 is how the LC-3 unit control proves that reuse is detectable.

   Validation runs before the manager starts, and any error names the flag.
5. **Regeneration.** Run `controller-gen` for the CRD and deepcopy, then the controlplane-local client generation. `make verify-generated` (hardened by W-05 in change 1) must pass.

**Ordering.** 2.1 (types, CEL, flags, regeneration), then 2.2 (tests). This change starts after change 1, because both edit `cmd/operator/main.go`.

## Task ownership and acceptance

| Task | Role | Accepted when |
|---|---|---|
| 2.1 | controlplane-engineer | tenant-model "Suspend field", "Per-tenant image field", "Lifecycle flags"; CRD regenerated and `verify-generated` clean |
| 2.2 | controlplane-engineer | envtest: tag-only and malformed-digest images rejected, a valid digest accepted. Unit: grace 0 and negative refused; quarantine negative refused and 0 accepted |

There is no core-engineer task.

## Risks / Trade-offs

- [The CEL regex rejects a legitimate registry form] → It accepts any registry host with a port and any repository path. The pattern is anchored only on the `@sha256:` suffix and a single optional tag.
- [Flag defaults are too long for e2e] → The harness overrides them (`--deletion-grace-period=90s`).

## Migration Plan

This is an additive CRD schema change. Applying the regenerated CRD does not alter stored Tenants. Rollback means re-applying the previous CRD, after removing any `suspend` or `headscaleImage` values set in the meantime.
