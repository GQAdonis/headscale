---
name: headscale-policy
description: Reads, validates and updates the headscale access policy, covering ACLs and grants, groups, tag owners, auto-approvers for routes and exit nodes, SSH rules and policy tests, in both file mode and database mode. Use when the user asks to "change the ACL", "restrict access between devices", "who can reach what", "add a tag owner", "allow SSH", "auto-approve routes", "validate the policy", "policy check", or when devices can or cannot reach each other unexpectedly.
license: BSD-3-Clause
compatibility: Requires bash, curl and jq; kubectl for tenants; the headscale binary for CLI access.
metadata:
  author: GQAdonis
  version: "0.1.0"
---

# Headscale policy

The policy decides which devices can reach which, who may use which tag, which routes are approved automatically and
who may SSH where. It is one HuJSON document.

Set the target first (see the `headscale-connect` skill).

## 1. Find the mode

The mode decides how the policy is changed. It is `policy.mode` in the server configuration.

| Mode       | Where the policy lives        | How to change it                                                          |
| ---------- | ----------------------------- | ------------------------------------------------------------------------- |
| `file`     | The file at `policy.path`     | Edit the file, then reload headscale (SIGHUP or restart). The API refuses updates. |
| `database` | The database                  | `policy set` on the CLI, or the API.                                      |

No policy at all (mode `file` with an empty path, or nothing stored in the database) means every device can reach every
other device. In file mode with an empty path, `policy get` and `GET /api/v1/policy` fail with HTTP 500: there is no
policy to read.

**Multi-tenant control plane:** tenants are rendered with `policy.mode: file` and no path. Every device in a tenant can
reach every other, and the policy cannot be changed through the API or the CLI. Separate groups by putting them in
different tenants. Say this plainly when asked to restrict access inside a tenant.

## 2. Read

```sh
scripts/hs-cli -- policy get
scripts/hs-api GET /api/v1/policy | jq -r .policy
```

## 3. Validate before every change

```sh
scripts/hs-cli -- policy check --file ./policy.hujson
jq -Rs '{policy: .}' ./policy.hujson > ./policy.body.json
scripts/hs-api POST /api/v1/policy/check @./policy.body.json
```

`policy check` (0.30+) validates against the server's real users and nodes and runs the policy's `tests` and `sshTests`
blocks. Never apply a policy that fails it. On older servers, validate with the same binary version in a test instance.

## 4. Apply (database mode)

Save the current policy first so there is a way back.

```sh
scripts/hs-cli -- policy get > ./policy.before.hujson
scripts/hs-cli -- policy set --file ./policy.hujson
# or
scripts/hs-api PUT /api/v1/policy @./policy.body.json
```

MCP tools: `policy_get`, `policy_check`, `policy_set`.

## Rules

- **Show the diff and get a yes before applying.** A wrong policy cuts devices off at once, including from each other.
- A policy with rules is default-deny: anything not allowed is blocked. Adding the first rule to an allow-all tailnet
  blocks everything else.
- From 0.30: an empty document is rejected; `{}` allows everything; a policy without `acls` or `grants` allows only
  tailnet addresses; tag owners must be listed directly in `tagOwners`; SSH `dst` rejects `autogroup:member`.
- Add `tests` for every rule that matters, so `policy check` proves the intent.
- If an invalid policy is stored in the database and the server will not start, use
  `policy set --file <good> --bypass-server-and-access-database-directly --force` with the server stopped. Before 0.30
  the flag is `--bypass-grpc-and-access-database-directly`.

## Reference

- Shapes and examples for groups, tags, grants, auto-approvers and SSH: [references/policy-patterns.md](references/policy-patterns.md)
- Full syntax: <https://headscale.net/stable/ref/policy/>
- Behaviour before 0.30: [references/versions.md](references/versions.md)
