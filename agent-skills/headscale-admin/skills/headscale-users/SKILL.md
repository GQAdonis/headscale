---
name: headscale-users
description: Creates, lists, renames and deletes headscale users, and explains how users relate to nodes, pre-auth keys, tags and OIDC logins. Use when the user asks to "add a headscale user", "list users", "rename a user", "delete a user", "who owns this node", or when a pre-auth key or node needs an owner.
license: BSD-3-Clause
compatibility: Requires bash, curl and jq; kubectl for tenants; the headscale binary for CLI access.
metadata:
  author: GQAdonis
  version: "0.1.0"
---

# Headscale users

A user owns nodes and pre-auth keys. Since 0.28 a node is owned either by a user or by its tags, never both.

Set the target first (see the `headscale-connect` skill). Examples use the CLI through `scripts/hs-cli`; add
`--tenant <name>` for a tenant. The HTTP form is shown where it differs usefully.

## Tasks

| Task          | CLI                                                                     | HTTP (0.30+)                                            |
| ------------- | ----------------------------------------------------------------------- | ------------------------------------------------------- |
| List          | `hs-cli -- users list -o json`                                          | `hs-api GET /api/v1/user`                               |
| Find by name  | `hs-cli -- users list --name alice -o json`                             | `hs-api GET '/api/v1/user?name=alice'`                  |
| Create        | `hs-cli -- users create alice --display-name "Alice" --email a@example.com` | `hs-api POST /api/v1/user '{"name":"alice"}'`        |
| Rename        | `hs-cli -- users rename --identifier 3 --new-name alicia`               | `hs-api POST /api/v1/user/3/rename/alicia`              |
| Delete        | `hs-cli -- users destroy --identifier 3 --force`                        | `hs-api DELETE /api/v1/user/3`                          |

MCP tools, when the `headscale` server is connected: `users_list`, `user_create`, `user_rename`, `user_delete`.

## Rules

- Use the numeric ID for anything that changes a user. Names can repeat across OIDC and local users.
- **Deleting a user is destructive.** List the user's nodes and keys first (`nodes list --user <name>`,
  `preauthkeys list`), show them, and get an explicit yes. A user that still owns nodes cannot be deleted; delete or
  re-register the nodes first. Pass `--force` once the user has agreed: without a terminal the CLI's prompt reads
  "no" and exits 0 without deleting. List users again to confirm.
- A user created by an OIDC login cannot be renamed; the name comes from the identity provider.
- In a tenant of the multi-tenant control plane, the operator creates one user named after the tenant. Add more users
  for separate key ownership if needed; do not delete the tenant user, the operator's pre-auth key belongs to it.

## Old and new

Before 0.19 users were called namespaces. The `--namespace` flag and `namespace` alias were removed in 0.29. See
[references/versions.md](references/versions.md).
