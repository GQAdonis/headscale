---
name: tenant-access
description: Gets working access to one tenant of the headscale multi-tenant control plane, by reading its pre-auth key and admin key safely into files, minting keys for more devices, joining the first device, and pointing the headscale administration skills at that tenant. Use when the user asks to "join a device to a tenant", "get the tenant's auth key", "the tenant key was already used", "mint a key for the tenant", "administer the tenant's nodes or users", or "give the customer their admin key". Use this rather than headscale-keys or headscale-clients when the server is a tenant.
license: BSD-3-Clause
compatibility: Requires bash, curl, jq and kubectl with read access to Secrets in the tenant's namespace. Joining a device needs the Tailscale client on that device.
metadata:
  author: GQAdonis
  version: "0.1.0"
---

# Work inside one tenant

Each tenant is a complete headscale. Its credentials are two Secrets in namespace `tenant-<name>`:

| Secret            | Field         | What it is                                                              |
| ----------------- | ------------- | ----------------------------------------------------------------------- |
| `tenant-preauth`  | `preauth-key` | One single-use key for the first device. `login-server` holds the URL.  |
| `headscale-admin` | `api-key`     | The tenant's admin API key. Full access to that tenant only.            |

Always read a field **by name**. The Secret has more than one field; taking "the first" returns the wrong value.

## Join the first device

```sh
( umask 077
  kubectl -n tenant-acme get secret tenant-preauth -o jsonpath='{.data.preauth-key}' | base64 -d > ./first.key )
host=$(kubectl get tenant acme -o jsonpath='{.status.hostname}')
sudo tailscale up --login-server "https://${host}" --auth-key "file:$PWD/first.key" --hostname <device name>
rm ./first.key
```

Check with `tailscale status` and `tailscale netcheck`; the preferred relay should be the shared one.

## Keys for more devices

After the first device joins, `tenant-preauth` still holds that key, now used. The operator does not replace a used key.
Mint one per device (or a reusable one for a fleet):

```sh
scripts/hs-cli --tenant acme --secret-out ./device2.key .key -- \
  preauthkeys create --user acme --expiration 1h
```

`--user acme` is the user the operator created, named after the tenant (headscale 0.30 accepts a user name here). Key types and their trade-offs are in the
`headscale-keys` skill.

## Administer the tenant

Every `headscale-admin` skill works against a tenant once the target is set:

```sh
export HEADSCALE_TENANT=acme
scripts/hs-api GET /api/v1/node | jq '.nodes[] | {id, name, ipAddresses, online}'
scripts/hs-cli -- users list
```

Or pass `--tenant acme` on each call. With the MCP server, pass `tenant: "acme"` to any headscale tool.

What differs from a stand-alone headscale:

- **No policy.** Every device in the tenant reaches every other, and the policy cannot be set. Use separate tenants to
  separate groups.
- **DNS, relays and server configuration are generated** by the operator and cannot be changed per tenant.
- **Routes are approved by hand** (`headscale-routes` skill); there are no auto-approvers.
- Do not delete the user named after the tenant.

## Hand a tenant to its owner

A customer who should manage their own devices needs the hostname and the admin key.

```sh
( umask 077
  kubectl -n tenant-acme get secret headscale-admin -o jsonpath='{.data.api-key}' | base64 -d > ./acme-admin.key )
```

Give them the file through a channel suited to secrets, never the conversation, a ticket or chat. Tell them:

- API base: `https://<hostname>/api/v1`, documentation at `/api/v1/docs`.
- The key expires (90 days by default). The operator replaces it only when the tenant's headscale rejects it, and the
  replacement lands in the Secret, not with the customer. Agree how they get the new one.
- Remote CLI: `HEADSCALE_CLI_ADDRESS=https://<hostname>` and `HEADSCALE_CLI_API_KEY` from the file.

## Rules

- Keys go to mode-0600 files and are deleted after use. Nothing secret is echoed, logged or pasted.
- Reading another tenant's Secret gives full control of that tenant. Confirm which tenant is meant before reading.
- A key from one tenant never works on another.
