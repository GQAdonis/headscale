# Proposal: tenant-access-rules

## Why

Every device in a tenant reaches every other. That was acceptable while only an administrator could add devices. With `spec.signIn`, everyone who is allowed to join would reach every computer, and TailRemote, which leaves access control to the network, would let them control it.

## What Changes

- `spec.access`: administrators, and shares that let people reach other people's devices or the tenant's own. Present, even empty, it limits each person to their own devices plus what is listed.
- The operator compiles it into a headscale policy, stores it through the API without a restart, and restores it if it is changed.
- `AccessRulesReady` reports the result, warns while sign-in is on without rules, and never affects `Ready`.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `tenant-instance`: ADDED "Access rules" and "People in access rules".

## Impact

- Code: `controlplane/`; manifests: CRD.
- **No headscale core change.** Tenants without `spec.access` keep their behaviour.
- **Not covered:** rules per port, per device or for tags.
