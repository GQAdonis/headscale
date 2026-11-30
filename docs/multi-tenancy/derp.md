# Shared DERP

All tenants use one DERP relay, the shared derper at `derp.know-me.tools`. Each tenant's headscale lists only that relay
in its DERP map (one region, ID `900`, code `know-me`; no URL-fetched maps; the embedded DERP server is off). Clients
still connect directly to each other when they can; the relay carries traffic only when they cannot.

Because the relay is shared and public, it must not forward packets for strangers. The derper therefore asks the operator
to verify every connecting client, and it **fails closed**: a client is admitted only when some Ready tenant knows its
node key.

## Components

| Object                                   | Namespace             | Purpose                                                                    |
| ---------------------------------------- | --------------------- | -------------------------------------------------------------------------- |
| Deployment `derper` (1 replica)          | `controlplane-derp`   | `tailscale.com/cmd/derper` with `-verify-client-url-fail-open=false`.      |
| Service `derper` (LoadBalancer)          | `controlplane-derp`   | 443/tcp to 8443, 80/tcp to 8080, 3478/udp (STUN).                          |
| Certificate `derp` and Secret `derp-tls` | `controlplane-derp`   | `derp.know-me.tools`, from ClusterIssuer `tenant-wildcard`.                |
| NetworkPolicies                          | `controlplane-derp`   | Default deny; ingress on the three ports; egress to cluster DNS and the operator on 8081 only. |
| Service `controlplane-verify` (ClusterIP)| `controlplane-system` | Port 8081, the operator's `/verify` endpoint.                              |
| NetworkPolicy `controlplane-operator-ingress` | `controlplane-system` | Admits only the derper pods to 8081.                                  |

The derper's DNS record is separate from the tenants' wildcard. See [Install](install.md#dns).

## How a client is admitted

```text
client --TLS--> derper --POST /verify {"NodePublic","Source"}--> controlplane-verify:8081
                                                                       |  fan-out to Ready tenants only
                                                                       v
                                       http://headscale.tenant-<t>.svc:8080/verify   (headscale's own check)
```

The operator asks every Ready tenant's headscale whether it knows the node key and answers the derper. Any one admit
wins. Calls run concurrently (at most 16 per decision, in shuffled order), each with a 2 second timeout and a 4 second
overall deadline, below the derper's own 5 second timeout. Every operator replica answers `/verify`, not only the leader.
A tenant that is not Ready is not asked, so its nodes cannot use the relay until it is. A tenant that is being deleted or
is suspended is never asked either, whatever its Ready condition: the operator reads the Tenant's deletion timestamp and
`spec.suspend` directly, so it stops the moment the request is made, and an admit that tenant gave earlier is dropped from
the cache. Its nodes are denied, with the reason below.

### Decision table

| Situation                                                        | Answer to the derper | Metric `reason`              |
| ---------------------------------------------------------------- | -------------------- | ---------------------------- |
| A tenant admits the node key                                     | admit                | `tenant_admit`               |
| An unexpired cached admit for the node key                       | admit                | `cache`                      |
| Every Ready tenant explicitly denies                             | deny                 | `all_deny`                   |
| No tenant admits and at least one call timed out, failed or returned a status other than 200, or the tenant list failed | deny | `fail_closed`   |
| No tenant is Ready                                               | deny                 | `no_tenants`                 |
| No tenant admits, and the node key was last admitted by a tenant that is being deleted | deny | `tenant_deleting`            |
| No tenant admits, and the node key was last admitted by a tenant that is suspended | deny     | `tenant_suspended`           |
| The request is malformed                                         | deny                 | `malformed`                  |
| The client address exceeded its rate limit                       | deny                 | `rate_limited`               |
| The global limit of concurrent verifications was reached         | deny                 | `overloaded`                 |

The last two rows only change the label of a deny. The operator keeps a bounded record (10,000 keys) of which tenant last
admitted each node key, so it can say why a deny happened even though a deleting or suspended tenant, scaled to 0, cannot
be asked. That record is never used to admit anyone. A deny that has no such record keeps its ordinary reason.

The record is kept in memory by each operator replica. The derper's `/verify` client keeps a single connection, so one
replica may answer most or all checks, and only a replica that saw the admit can label the later deny `tenant_deleting`
or `tenant_suspended`. A replica that did not keeps the ordinary reason, so `reason` counts differ between replicas:
sum them across pods. In the boundary run (`20261114T204003Z`, scenarios LC-1 and LC-4) the denies were answered by the
one replica that had admitted the key.

An admit from one tenant wins even when other tenants failed to answer. When the derper cannot reach the operator at all,
or gets a non-200 answer or `Allow:false`, it refuses the client; it never falls open. Denies are never cached. The client retries on its next connection attempt, which is how a
`rate_limited` or `overloaded` deny resolves.

## Bounds and rate limits

| Flag on the operator           | Default | Effect                                                                      |
| ------------------------------ | ------- | --------------------------------------------------------------------------- |
| `--verify-global-inflight`     | `64`    | Verifications fanning out at once; more are denied immediately (`overloaded`). |
| `--verify-per-source-rate`     | `2`     | Verifications per second per client address (`rate_limited` beyond it).     |
| `--verify-per-source-burst`    | `10`    | Burst of that rate.                                                         |
| `--verify-cache-ttl`           | `10s`   | How long an admit is cached per node key (maximum `1m`; `0` disables).      |
| `--verify-cache-size`          | `10000` | Maximum cached admits.                                                      |

Cached admits are not rate-limited. The limits cap what an unauthenticated flood of unknown keys can cost the operator;
the deployment adds two operator replicas, a PodDisruptionBudget and a 512Mi memory limit. The derper itself runs without its accept-rate flags: at the pinned tailscale version they make derper exit when the limit trips, which would turn a flood into a relay outage.

!!! warning "Clients behind one NAT share a rate limit"

    The per-source limit is keyed on the client address the derper sees. Clients behind one NAT or egress gateway share
    it. If more than about ten of them reconnect at once, for example after a derper restart, the rest are denied with
    `rate_limited` and admitted on later retries at two per second, so a large site can take tens of seconds to reconnect
    fully. Watch `controlplane_verify_decisions_total{reason="rate_limited"}` after a restart. If large shared-address
    sites are expected, raise `--verify-per-source-burst` and `--verify-per-source-rate`.

## Revocation bound

Admission is checked only when a client connects to the derper:

- A node removed from its tenant **keeps a DERP session it already holds** until that session disconnects. No cache
  setting changes this.
- After it disconnects it can reconnect from the operator's admit cache for up to the cache TTL (`--verify-cache-ttl`,
  default 10 seconds, at most 60 seconds).
- Deleting or suspending a tenant denies its nodes **new** admissions at once, but an established session is not cut
  (accepted risk A4 and A13 on [Limitations](limitations.md#accepted-risks)).
- headscale's `/verify` admits every registered node, **expired ones included**. Expiring a node does not revoke relay
  access. Deleting it does, at its next connect.

To make every client verify again, restart the derper:

```sh
kubectl -n controlplane-derp rollout restart deployment/derper
```

This drops all relay sessions; clients reconnect and are checked. Mind the NAT note above.

## Certificate renewal

The derper loads its certificate once at start (`-certmode=manual`, files projected from Secret `derp-tls`). When
cert-manager renews the Secret, restart the Deployment with the command above before the old certificate expires. The
restart is not automated; a reloader that restarts workloads on Secret change can do it.

## Isolation limits of a shared relay

- **Any-admit-wins.** A compromised tenant instance that answers "admit" for every key would open the relay to anyone.
  Each admit is counted per admitting tenant (`controlplane_verify_tenant_admits_total{tenant}`) and logged with the
  tenant and a node key prefix, so an admit by an unexpected tenant is visible.
- **Presence oracle.** One tenant's node can probe whether another tenant's node key is connected to the relay and can
  send frames to it. Payloads are end-to-end encrypted and are dropped by the receiver; they are not exposed.
- **Plain HTTP inside the cluster.** The derper-to-operator and operator-to-tenant `/verify` calls are plain HTTP;
  NetworkPolicy is the only authentication.

These are accepted; see [Limitations](limitations.md).
