## Context

Extend the [isolated route work in #11](https://github.com/GQAdonis/headscale/issues/11) with a GPU-specific disposable tenant recipe. Limit each test tenant to one bridge and one worker. Keep the primary network separate. The trusted bridge dials a pinned userspace listener that forwards only approved operations to one loopback or socket destination. Bind mutual authentication to the lease and worker generation.

Specify one-use ephemeral enrollment, restricted bootstrap, no worker admin credentials, no subnet routes, forwarding, SSH, exit node or public ingress. Define explicit peer removal and an independent cleanup path. Use an isolated branch and test environment. Keep production deployment workflows untouched.

## Decisions

Versioned topology, enrollment and revocation procedure, fixed path allowlist, controlled canary inventory and cleanup runbook. W06 owns the live two-peer observations.

## Risks and rollback

Tenant membership alone cannot restrict one worker to one application. Keep the proposed change isolated. Withdraw candidate admission on failure. Preserve the previous binary, configuration and evidence. A route with an unresolved external effect stays under reconciliation and cannot be marked closed. Restore no worker by replaying an unconfirmed create.

## Verification

Isolated topology and canary inventory, negative route cases and a cleanup procedure. No production operator changes. Evidence belongs to the phase packet. Each host, provider, profile and route needs its own observations. A witness can be reused only within the identical scope, candidate, run and attempt.
