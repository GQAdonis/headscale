---
name: headscale-derp
description: Configures and debugs headscale DERP relays, covering the embedded relay, custom DERP maps, using or removing Tailscale's public relays, client verification, and STUN. Use when the user asks about "DERP", "relay", "devices cannot connect directly", "connections are slow or relayed", "set up our own relay", "netcheck shows no DERP", "STUN", or "verify clients". For the shared relay of the multi-tenant control plane, use tenancy-relay instead.
license: BSD-3-Clause
compatibility: Requires access to the headscale configuration file and a way to restart the server. Client checks use the tailscale CLI.
metadata:
  author: GQAdonis
  version: "0.1.0"
---

# Headscale DERP relays

Devices connect to each other directly when they can. When they cannot (strict NAT, blocked UDP), traffic goes through
a DERP relay, still end-to-end encrypted. STUN, on UDP 3478, is how devices discover their public address to attempt a
direct path.

## Choose a setup

| Setup                                 | Configuration                                                                   |
| ------------------------------------- | ------------------------------------------------------------------------------- |
| Tailscale's public relays (default)   | `derp.urls: [https://controlplane.tailscale.com/derpmap/default]`               |
| Headscale's embedded relay            | `derp.server.enabled: true`, with a region and `stun_listen_addr`               |
| Your own derper instances             | A DERP map file listed in `derp.paths`                                          |
| Only your relays                      | One of the two above, and `derp.urls: []`                                       |

Embedded relay:

```yaml
derp:
  server:
    enabled: true
    region_id: 999
    region_code: "home"
    region_name: "Home relay"
    verify_clients: true # admit only nodes this headscale knows
    stun_listen_addr: "0.0.0.0:3478"
  urls: []
  auto_update_enabled: false
```

The embedded relay needs headscale reachable on TCP 443 with a real certificate, and UDP 3478 open for STUN.

Custom map (`derp.paths: [/etc/headscale/derp.yaml]`):

```yaml
regions:
  900:
    regionid: 900
    regioncode: "ours"
    regionname: "Our relay"
    nodes:
      - name: 900a
        regionid: 900
        hostname: derp.example.com
        stunport: 3478
        derpport: 443
```

## Check

```sh
tailscale netcheck                 # reachable regions, latency, whether UDP works
tailscale debug derp <region code> # detailed check of one region
tailscale ping <peer>              # "via DERP(<code>)" or a direct address
curl -sS -o /dev/null -w '%{http_code}\n' https://derp.example.com/derp/probe
```

`tailscale ping` reporting DERP at first and a direct address after a few packets is normal.

## Rules

- A relay open to the internet without client verification relays for anyone who knows its address. Use
  `verify_clients: true` on the embedded relay, or `-verify-client-url` on a standalone derper.
- Removing Tailscale's relays (`urls: []`) leaves your relay as the only fallback. If it is down, devices without a
  direct path cannot connect.
- Validate the configuration before restarting (`headscale configtest`). From 0.30 the DERP map is checked more
  strictly and may be HuJSON or YAML.
- A relay needs a certificate clients trust; a self-signed one fails silently on most clients.
- **Multi-tenant control plane:** every tenant uses one shared relay (region `900`) and nothing else, and that relay
  admits a device only if some Ready tenant knows it. It is not configurable per tenant. See the `tenancy-relay` skill.

Full reference: <https://headscale.net/stable/ref/derp/>. Version notes: [references/versions.md](references/versions.md).
