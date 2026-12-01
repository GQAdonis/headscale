---
name: headscale-nodes
description: Lists, inspects, registers, renames, tags, expires, updates and deletes the devices (nodes) of a headscale tailnet, and approves or rejects pending interactive logins. Use when the user asks to "list headscale nodes", "show devices", "remove a device", "revoke a laptop", "rename a node", "tag a node", "approve a login", "register a node", "expire a node", or "which devices are online".
license: BSD-3-Clause
compatibility: Requires bash, curl and jq; kubectl for tenants; the headscale binary for CLI access.
metadata:
  author: GQAdonis
  version: "0.1.0"
---

# Headscale nodes

Set the target first (see the `headscale-connect` skill). For a tenant, put `--tenant <name>` before the method
(`hs-api`) or before `--` (`hs-cli`).

## Read

```sh
scripts/hs-api GET /api/v1/node | jq '.nodes[] | {id, name, givenName, user: .user.name, ipAddresses, online, tags}'
scripts/hs-cli -- nodes list                       # table
scripts/hs-cli -- nodes list --user alice -o json
scripts/hs-api GET /api/v1/node/7
```

`name` is the hostname the device reported; `givenName` is the unique name used in MagicDNS.

## Change

| Task                         | CLI                                                           | HTTP (0.30+)                                              |
| ---------------------------- | ------------------------------------------------------------- | --------------------------------------------------------- |
| Rename                       | `hs-cli -- nodes rename laptop-2 --identifier 7`              | `hs-api POST /api/v1/node/7/rename/laptop-2`              |
| Set tags (replaces the list) | `hs-cli -- nodes tag --identifier 7 --tags tag:server,tag:db` | `hs-api POST /api/v1/node/7/tags '{"tags":["tag:server"]}'` |
| Expire (force a new login)   | `hs-cli -- nodes expire --identifier 7`                       | `hs-api POST /api/v1/node/7/expire`                       |
| Delete (revoke)              | `hs-cli -- nodes delete --identifier 7 --force`               | `hs-api DELETE /api/v1/node/7`                            |
| Ask the client to update     | `hs-cli -- nodes update-client --identifier 7` (0.30+)        | v2 API                                                    |
| Back-fill missing addresses  | `hs-cli -- nodes backfillips --force`                         | `hs-api POST '/api/v1/node/backfillips?confirmed=true'`   |

MCP tools: `nodes_list`, `node_get`, `node_rename`, `node_set_tags`, `node_expire`, `node_delete`, `node_update_client`.

Routes and exit nodes are in the `headscale-routes` skill.

## Interactive logins

A device joined with `tailscale up --login-server <url>` and no key shows a URL containing an auth ID. An administrator
then decides:

```sh
scripts/hs-cli -- auth register --auth-id <id> --user alice    # register it to a user
scripts/hs-cli -- auth approve --auth-id <id>                  # approve a pending session
scripts/hs-cli -- auth reject --auth-id <id>
```

Confirm with the person that the request is theirs before registering; the ID is all that ties the request to a device.

## Rules

- **Delete versus expire.** Deleting removes the node and revokes it. Expiring only forces a new login; the node keeps
  its place and, on a relay that verifies clients, its relay access. To revoke a device, delete it.
- **Confirm before deleting.** Show the node's name, user, addresses and last-seen time and get an explicit yes.
  Then pass `--force`: without a terminal the CLI's own prompt reads "no", prints "Node not deleted" and still exits 0.
  Check the node is gone afterwards.
- **Tags change ownership.** Tagging a user-owned node makes it tag-owned; it leaves the user. Tags must start with
  `tag:`, be lowercase and, when a policy exists, be allowed by `tagOwners`.
- A deleted device keeps any relay session it already holds until that session ends.
- A node cannot be moved to another user. Delete it and join it again with a key of the new user.

## Old and new

`nodes register --key` (before 0.29) became `auth register --auth-id`. `nodes move` was removed in 0.28. The `machine`
alias was removed in 0.29. See [references/versions.md](references/versions.md).
