---
name: tenancy-relay
description: Checks, explains and maintains the shared DERP relay of the headscale multi-tenant control plane, covering DNS and reachability, STUN, why a device was admitted or refused, the admission cache and rate limits, certificate renewal, and forcing every device to be verified again. Use when the user asks "is the relay working", "devices cannot relay", "netcheck shows no DERP", "verify derp DNS", "why was this device denied", "renew the relay certificate", "restart the derper", or "revoke relay access".
license: BSD-3-Clause
compatibility: Requires bash, curl and kubectl with access to the controlplane-derp and controlplane-system namespaces. Client checks use the tailscale CLI.
metadata:
  author: GQAdonis
  version: "0.1.0"
---

# The shared relay

All tenants use one DERP relay at `derp.<base-domain>` (region `900`). It admits a device only when the operator
confirms that some Ready tenant knows the device's key, and it refuses when the operator cannot be asked.

## Check it end to end

```sh
kubectl -n controlplane-derp get deploy derper
kubectl -n controlplane-derp get service derper -o jsonpath='{.status.loadBalancer.ingress[0].ip}{"\n"}'
dig +short derp.<base-domain>                        # must equal the address above, not the Gateway's
curl -sS -o /dev/null -w '%{http_code}\n' https://derp.<base-domain>/derp/probe      # expect 200
```

From a joined device:

```sh
tailscale netcheck                # the shared region should be listed with a latency
tailscale debug derp <region code>
```

STUN is UDP 3478 on the same address. A blocked STUN port does not stop relaying over 443, but devices then fail to find
direct paths. Tailscale's STUN servers ignore plain STUN probes, so test with `tailscale netcheck`, not a generic tool.

## Why a device was admitted or refused

The operator logs one line per decision and counts them:

```sh
kubectl -n controlplane-system logs -l app.kubernetes.io/name=controlplane-operator --prefix --tail=-1 |
  grep 'verify decision' | tail -20
```

| Reason             | Meaning                                                                          |
| ------------------ | -------------------------------------------------------------------------------- |
| `tenant_admit`     | A tenant knows the key. Admitted.                                                |
| `cache`            | Admitted from a recent decision (10 seconds by default).                         |
| `all_deny`         | Every Ready tenant said no: the key is not registered anywhere.                  |
| `no_tenants`       | No tenant is Ready.                                                              |
| `fail_closed`      | A tenant did not answer in time. Refused rather than guessed.                    |
| `tenant_suspended` | The key's tenant is suspended.                                                   |
| `tenant_deleting`  | The key's tenant is being deleted.                                               |
| `rate_limited`     | Too many checks from one address (many devices behind one NAT).                  |
| `overloaded`       | Too many checks at once.                                                         |

The reason is recorded per operator replica. The command above reads both pods (`--prefix` names each line's pod); sum
metrics across them too.

## Maintenance

**Force every device to be verified again** (drops all relay sessions; devices reconnect within seconds):

```sh
kubectl -n controlplane-derp rollout restart deployment/derper
kubectl -n controlplane-derp rollout status deployment/derper
```

Confirm first: sites with many devices behind one address reconnect at about two per second after the first ten.

**Certificate renewal.** The relay reads its certificate only at start. After the certificate Secret is renewed, restart
the Deployment as above before the old one expires. Where the certificate is copied from another namespace by the deploy
workflow, run the deploy first so the copy is current.

**Check the certificate's expiry:**

```sh
echo | openssl s_client -connect derp.<base-domain>:443 -servername derp.<base-domain> 2>/dev/null |
  openssl x509 -noout -enddate
```

## What revocation does and does not do

- Deleting a device, or suspending or deleting its tenant, refuses it **new** relay connections at once.
- A session the device already holds lasts until it disconnects. Restart the relay to end it.
- Expiring a device does not revoke relay access; deleting it does.
- Direct device-to-device paths never involve the relay and are not affected.

## Rules

- The relay runs one replica. A restart is a short outage for devices that depend on it.
- Do not add connection-limit flags to the derper; at the pinned version they make it exit when the limit trips.
- The relay and the tenants' Gateway must be different addresses. A `derp` record pointing at the Gateway breaks
  relaying for everyone.
