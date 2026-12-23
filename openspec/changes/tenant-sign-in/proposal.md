# Proposal: tenant-sign-in

## Why

People can join a tenant only with a key or an administrator's command. TailRemote needs them to sign in with their own account from computers and phones, and the owner wants to choose the Ory service, hosted or self-hosted, per tenant.

## What Changes

- `spec.signIn`: service address, client ID, the key of the stored client secret, and allowed emails or domains.
- `--default-sign-in-issuer` for tenants that name no service.
- The operator checks a new service before using it, keeps the previous one until then, and restarts an instance that started during an outage.
- `SignInReady` reports the result and never affects `Ready`.
- Tenants with sign-in, and the operator, may reach public addresses on port 443.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `tenant-instance`: ADDED "Sign-in with an account" and "Sign-in service check".

## Impact

- Code: `controlplane/`; manifests: CRD, tenant workload role, operator egress and flags.
- **No headscale core change.**
- **Not covered:** the check cannot tell whether the client ID and secret are right. A test sign-in belongs to a later administrator page.
