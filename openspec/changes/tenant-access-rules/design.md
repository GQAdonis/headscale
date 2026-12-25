# Design: tenant-access-rules

## Decisions

1. **Own devices by default, once set.** Absent keeps today's behaviour, because switching existing tenants would cut their devices off from each other. `AccessRulesReady=False/AccessUnrestricted` makes the open state visible while people can sign in.
2. **People are written by provider identity, not email.** headscale matches `name@` against email addresses first and usernames second. At Ory, people choose their username. Someone allowed to join could take an administrator's address as username and hold their rights until the administrator signs in. The identity (issuer and subject) cannot be chosen. Changing the matching in headscale was rejected: the fork keeps the core as upstream has it.
3. **The tenant's own user has only a name.** Its token is used only while exactly one user has that name and it is local. Otherwise those shares are left out and the condition says so. Between two checks headscale itself matches nobody for an ambiguous name.
4. **Database policy mode, written through the API.** A file would need a restart per change, and per administrator who joins. The mode changes only with `spec.access`, so other tenants keep their configuration.
5. **No stage.** The shared relay denies a tenant that is not `Ready`; a refused rule must not disconnect everyone.

## Accepted

- A person who joins waits up to a minute for access beyond their own devices.
- When `access` is first set, the instance runs without rules between its restart and the first successful write, as it did before. This is normally seconds, but lasts as long as writing fails. headscale cannot store a policy before it runs in database mode. `AccessRulesReady` stays False and says that no rules are in force.
- In the same way, the stored rules from before apply until the first write when `access` is removed and set again, and when a suspended tenant resumes.
- An address that moved to another account counts for both until the old account signs in again, because headscale updates addresses only then. Documented for administrators.
- A compromised instance can change its user list on every call and so cause extra reconciles. It could already do so with its pre-auth keys.
