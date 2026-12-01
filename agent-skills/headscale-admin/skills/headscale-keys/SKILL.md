---
name: headscale-keys
description: Creates, lists, expires and deletes headscale credentials, namely pre-auth keys for joining devices (single-use, reusable, ephemeral, tagged), admin API keys, and OAuth clients with scopes for the v2 API. Writes every new key to a private file instead of printing it. Use when the user asks to "create a pre-auth key", "mint an auth key", "get a key to join a device", "make an API key", "rotate the API key", "create an OAuth client", "revoke a key", or "the auth key was already used".
license: BSD-3-Clause
compatibility: Requires bash, curl and jq; kubectl for tenants; the headscale binary for CLI access.
metadata:
  author: GQAdonis
  version: "0.1.0"
---

# Headscale keys

Set the target first (see the `headscale-connect` skill). For a tenant, put `--tenant <name>` before the method
(`hs-api`) or before `--` (`hs-cli`).

**Every key is shown once, at creation.** Pre-auth keys are stored hashed from 0.28 and API keys always were; neither
can be read back. Create every key with `--secret-out` so the value goes to a mode-0600 file and never appears in the
transcript. The scripts refuse to create a key without it, and redact any `key` field they print.

## Pre-auth keys (join devices)

Pick the type before creating:

| Joining                             | Flags                    | Note                                                    |
| ----------------------------------- | ------------------------ | ------------------------------------------------------- |
| One device                          | (none)                   | Spent on first use. Safest to hand to someone else.     |
| Several devices from one script     | `--reusable`             | Anyone holding it can join until it expires. Keep it short. |
| Short-lived workloads (CI, pods)    | `--ephemeral`            | The node is removed after it goes offline.              |
| Servers that should be tag-owned    | `--tags tag:server`      | The node is owned by the tag, not the user.             |

```sh
scripts/hs-cli --secret-out ./device.key .key -- \
  preauthkeys create --user alice --expiration 1h
scripts/hs-cli -- preauthkeys list -o json          # ids, flags, used, expiration; no key values
scripts/hs-cli -- preauthkeys expire --id 12
scripts/hs-cli -- preauthkeys delete --id 12
```

HTTP form (0.30+): `user` is the numeric user ID as a string.

```sh
scripts/hs-api --secret-out ./device.key .preAuthKey.key POST /api/v1/preauthkey \
  '{"user":"1","reusable":false,"ephemeral":false,"expiration":"2026-12-31T00:00:00Z"}'
```

On servers before 0.30, `--user` takes only the numeric ID on some versions; look it up with `users list` first.

## API keys (administration)

An API key has full access to the server. Give it the shortest life that works.

```sh
scripts/hs-cli --secret-out ./api.key . -- apikeys create --expiration 90d
scripts/hs-cli -- apikeys list -o json
scripts/hs-cli -- apikeys expire --prefix <prefix>
```

To rotate: create the new key, switch every consumer to it, confirm they work, then expire the old one.

## OAuth clients (v2 API, 0.30+)

An OAuth client mints short-lived tokens limited to its scopes and tags. Prefer it over an API key for Terraform, CI and
anything that needs less than full access.

```sh
scripts/hs-cli --secret-out ./oauth.secret .key -- \
  oauth-clients create --scope devices:core --scope auth_keys --tag tag:ci --description "CI runners"
scripts/hs-cli -- oauth-clients list
scripts/hs-cli -- oauth-clients delete --id <id>
```

If the secret is not at `.key` in the JSON output on your version, inspect the field names with a throwaway client and
adjust the jq path; do not print the secret to find out.

Scopes: `auth_keys`, `oauth_keys`, `devices:core`, `devices:routes`, `devices:posture_attributes`, `policy_file`,
`feature_settings`, `users`, each with a `:read` variant, plus `all` and `all:read`.

A client secret can also join nodes directly. headscale returns it as `hskey-client-...`; the Tailscale client expects
`tskey-client-...`, so replace the prefix, then join with `--auth-key 'tskey-client-...?baseURL=<headscale url>'` and
`--advertise-tags` naming tags the client may assign (listed in `tagOwners`). Each join creates a tagged key. Details:
<https://headscale.net/stable/ref/api/>.

MCP tools: `preauthkeys_list`, `preauthkey_create`, `preauthkey_expire`, `apikeys_list`, `apikey_create`,
`apikey_expire`, `oauth_clients_list`, `oauth_client_create`, `oauth_client_delete`. The create tools take `output_file`
(an absolute path) and return the path, never the key. Without an `expiration` the MCP server uses 1h for pre-auth keys
and 90d for API keys. `apikey_create` and `oauth_client_create` exist only when the server runs with
`--allow-privileged-writes`.

## Rules

- Never print a key, paste one into a ticket, or pass one as a command-line argument. Hand over the file path.
- Use `--auth-key file:<path>` on the client so the key stays out of the process list.
- Expiring or deleting a key does not remove nodes that already joined with it.
- Confirm before expiring an API key or deleting an OAuth client: name what depends on it.
- In a tenant, Secret `tenant-preauth` holds one single-use key. After the first device joins it is used and is not
  replaced; mint further keys here.
- Delete key files after use.

See [references/versions.md](references/versions.md) for behaviour before 0.30.
