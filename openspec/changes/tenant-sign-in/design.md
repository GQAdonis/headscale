# Design: tenant-sign-in

1. **One kind of list.** headscale admits everyone when both lists are empty, and needs a match in both when both are set. Exactly one list is accepted, by the CRD and again by the renderer. Accepting either list would need a headscale core change.
2. **A separate condition.** `/verify` denies tenants that are not `Ready`, so a sign-in problem on `Ready` would disconnect joined devices.
3. **`status.signIn` is the setting in use.** A changed service, client or secret key waits for the check. A removed person does not: they leave the list of the previous service at once. New people wait. With nobody left, sign-in is off.
4. **A fixed Secret name.** RBAC can then grant `get` on `headscale-oidc` alone, and a Tenant cannot point at another Secret. A second key in it holds the next service's secret.
5. **The pod mounts the operator's copy**, Secret `headscale-signin`. headscale does not start without the secret, so an administrator's edit must not reach a starting pod, and only a changed value restarts it. A missing secret turns sign-in off; the copy is then emptied.
6. **Outage recovery.** headscale contacts the service only at start and then has no `/oidc/callback`. The operator sees the 404 and restarts it once the service answers, at most every 10 minutes, doubling to a day. **Accepted:** the restart makes the tenant not `Ready` for a moment, like any configuration change.
7. **The check is a request on someone else's behalf.** Only https on 443, public addresses tested on the dialled address, no redirects, no proxy, 10 seconds, 256 KiB. Results are reused for 50 seconds, and status texts are fixed, so a failing service cannot keep the reconcilers busy. Network policies exclude the same ranges.
