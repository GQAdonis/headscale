# Headscale behaviour by version

Find the server's version before choosing a command: `headscale version`, or `GET /version` on recent versions. When a
command here does not match what the server accepts, trust `headscale <command> --help` on that server.

## What changed, newest first

| Version | Change an administrator notices                                                                                                    |
| ------- | ---------------------------------------------------------------------------------------------------------------------------------- |
| 0.30    | gRPC is gone. The CLI and every client use the HTTP API. OpenAPI 3.1 at `/api/v1/openapi.yaml`, docs at `/api/v1/docs`; `/swagger` is removed. |
| 0.30    | New Tailscale-compatible v2 API under `/api/v2`, with OAuth clients and scopes (`headscale oauth-clients`). The Tailscale Terraform provider works against it. |
| 0.30    | API keys, pre-auth keys and OAuth credentials move to one table, hashed with SHA-256. API key IDs were renumbered.                  |
| 0.30    | Minimum Tailscale client is v1.84.0. Upgrades are supported only from 0.29.x.                                                       |
| 0.30    | An empty policy is rejected; `{}` allows everything. Tag ownership must be listed directly in `tagOwners`. Route prefixes with host bits are rejected. |
| 0.30    | Configuration: the `tls_*` keys are deprecated in favour of `tls.*`; `unix_socket_permission` must be a quoted octal string.         |
| 0.30    | `preauthkeys create --user` accepts a user name as well as an ID. `nodes update-client` asks a node to update itself.               |
| 0.29    | `headscale auth register --auth-id <id> --user <user>` replaces `headscale nodes register --key`. `auth approve` and `auth reject` handle pending sessions. |
| 0.29    | The old `--namespace` flag and the `namespace`, `machine` aliases are removed.                                                     |
| 0.28    | Tags are an identity: a node is owned either by a user or by its tags, never both. `headscale nodes move` and the `MoveNode` API are removed. |
| 0.28    | Pre-auth keys are stored hashed: shown once at creation, listed by prefix only. (API keys were always hashed.)                     |
| 0.26    | Routes are managed on the node: `headscale nodes approve-routes --identifier <id> --routes <prefixes>` and `nodes list-routes`. The separate `headscale routes` command is gone. |
| 0.23    | Policy is configured under `policy.mode` (`file` or `database`) and `policy.path`; DNS settings moved from `dns_config` to `dns`.   |
| 0.19    | "Namespaces" became "users".                                                                                                       |

## The same task, before and after 0.30

| Task                         | Before 0.30                                                                                   | 0.30 and later                                                              |
| ---------------------------- | --------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------- |
| Remote CLI                   | `HEADSCALE_CLI_ADDRESS=<host>:50443` (the gRPC port) and `HEADSCALE_CLI_API_KEY`              | `HEADSCALE_CLI_ADDRESS=https://<host>` (the normal HTTPS address) and `HEADSCALE_CLI_API_KEY` |
| HTTP API                     | `/api/v1` through grpc-gateway; Swagger at `/swagger`                                         | `/api/v1` natively; OpenAPI 3.1 at `/api/v1/openapi.yaml`. Errors keep 0.29's body `{code, message, details}`, and a bad API key gets a plain-text `Unauthorized` |
| Automation with Terraform    | Not available                                                                                 | v2 API with an OAuth client or an admin API key                             |
| Listing a pre-auth key       | Before 0.28 the full key could be read back                                                   | Only the prefix or ID; mint a new key if the value is lost                  |
| Register an interactive node | `headscale nodes register --user <user> --key <key>`                                          | `headscale auth register --auth-id <id> --user <user>`                      |
| Approve a subnet route       | 0.25 and earlier: `headscale routes enable -r <route-id>`                                     | `headscale nodes approve-routes -i <node-id> -r <prefixes>`                  |
| Allow-all policy             | An empty or missing policy                                                                    | A missing policy, or `{}`; an empty file is an error                        |
| Recover a broken stored policy | `policy set --bypass-grpc-and-access-database-directly`                                     | `policy set --bypass-server-and-access-database-directly --force`           |

## Rules that hold on every version

- A pre-auth key belongs to a user (or, from 0.28, to tags). Single-use unless `--reusable`.
- Deleting a node removes it. Expiring a node only forces it to log in again.
- The local CLI talks to the server over a unix socket and needs no key; it must run as a user that can open the socket.
- Database migrations only move forward. Back up the database before upgrading, and never start an older binary on a
  migrated database.
