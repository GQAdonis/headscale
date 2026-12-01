---
name: headscale-server
description: Operates a headscale server itself, covering the configuration file, TLS certificates, OIDC login, node expiry defaults, feature switches such as Taildrop and client auto-update, health, metrics and debug endpoints, backups, and upgrades with their breaking changes. Use when the user asks to "configure headscale", "set up OIDC or SSO", "enable TLS or Let's Encrypt", "headscale will not start", "check the config", "upgrade headscale", "back up headscale", "enable Taildrop", or "see headscale metrics".
license: BSD-3-Clause
compatibility: Requires shell access to the machine or container that runs headscale. The API checks use bash, curl and jq.
metadata:
  author: GQAdonis
  version: "0.1.0"
---

# Headscale server

These tasks change the server's configuration file and restart or reload it. They need access to the host, not an API
key.

## Before any change

```sh
headscale version
headscale configtest                      # validate the configuration file
cp /etc/headscale/config.yaml /etc/headscale/config.yaml.$(date +%Y%m%d%H%M%S)
```

Edit, run `configtest` again, then apply:

| Change                                        | How it takes effect                              |
| --------------------------------------------- | ------------------------------------------------ |
| Policy file, TLS certificate and key          | Reload: `systemctl reload headscale` (SIGHUP)    |
| Everything else                               | Restart: `systemctl restart headscale`           |

After a restart: `scripts/hs-api --no-auth GET /health` should return 200.

## Common settings

| Area              | Keys                                                                                                    |
| ----------------- | ------------------------------------------------------------------------------------------------------- |
| Address           | `server_url` (what clients use), `listen_addr`, `metrics_listen_addr`                                   |
| Addresses handed out | `prefixes.v4`, `prefixes.v6`, `prefixes.allocation`                                                  |
| Database          | `database.type` (`sqlite` or `postgres`) and its block                                                  |
| TLS (0.30+)       | `tls.cert_path` and `tls.key_path` for your own certificate, or `tls.acme` for Let's Encrypt            |
| Node expiry       | `node.expiry` (0 means never), `node.ephemeral` inactivity timeout                                      |
| Policy            | `policy.mode`, `policy.path` (see the `headscale-policy` skill)                                         |
| DNS               | `dns.*` (see the `headscale-dns` skill)                                                                 |
| Relays            | `derp.*` (see the `headscale-derp` skill)                                                               |
| Features          | `taildrop.enabled`, `auto_update.enabled`, `dns.certificates` and `dns.challenge` for `tailscale cert` and Serve |

The annotated example for the exact version is `config-example.yaml` in the release; read that rather than guessing a
key name.

## OIDC login

```yaml
oidc:
  issuer: https://idp.example.com/realms/main
  client_id: headscale
  client_secret_path: /etc/headscale/oidc_client_secret # keep the secret out of the config file
  scope: ["openid", "profile", "email"]
  allowed_domains: ["example.com"]
  pkce:
    enabled: true
```

- Register the redirect URI `<server_url>/oidc/callback` with the identity provider.
- Users are created on first login. Restrict who may log in with `allowed_domains`, `allowed_users` or `allowed_groups`.
- `oidc.expiry` or `use_expiry_from_token` controls how long a login lasts; it overrides `node.expiry` for those nodes.
- Provider notes and claim mapping: <https://headscale.net/stable/ref/oidc/>.

## Health, metrics, debug

```sh
scripts/hs-api --no-auth GET /health
curl -s http://127.0.0.1:9090/metrics | head          # on the server; never expose this port publicly
curl -s http://127.0.0.1:9090/debug/overview
```

The metrics address also serves debug pages (`config`, `policy`, `filter`, `derp`, `routes`). Keep it on loopback or a
private network.

## Back up

- SQLite: stop headscale or use `sqlite3 <db> ".backup '<file>'"`; copy the database, the noise private key and the
  configuration.
- Postgres: `pg_dump` of the headscale database, plus the noise private key and the configuration.

The noise private key identifies the server to every client. Without it, every device must join again.

## Upgrade

1. Read the changelog for every version between the current and the target, especially the breaking changes.
2. Back up as above.
3. Upgrade one minor version at a time. 0.30 accepts upgrades only from 0.29.x.
4. Run `headscale configtest` with the new binary before starting it.
5. Start, check `/health`, check `headscale nodes list`.

Migrations only move forward: never start an older binary on a database a newer one has opened. To go back, restore the
backup.

Breaking changes to expect when moving to 0.30 are in [references/versions.md](references/versions.md): the HTTP API
replaces gRPC (update remote CLI addresses and any gRPC clients), `tls_*` keys become `tls.*`, an empty policy is
rejected, and clients older than v1.84.0 stop working.

## Rules

- Never apply a configuration that fails `configtest`.
- Confirm before a restart on a server in use: connected devices keep working, but logins, key use and map updates stop
  until it is back.
- Do not change `prefixes` on a server with nodes; existing addresses do not move.
- **Multi-tenant control plane:** a tenant's configuration is generated by the operator and overwritten on each
  reconcile. Do not edit it. Server-level changes for all tenants are operator flags; see the `tenancy-install` skill.
