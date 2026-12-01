---
name: headscale-connect
description: Connects an agent to a headscale server and picks the right access path, namely the local CLI, the remote CLI, the v1 HTTP API, the Tailscale-compatible v2 API, or a tenant of the multi-tenant control plane. Detects the server version and loads the API key from a file or a Kubernetes Secret without printing it. Use when starting any headscale administration task, or when the user says "connect to headscale", "which headscale version", "set up the headscale API key", "headscale CLI is not working", or when another headscale skill needs a target.
license: BSD-3-Clause
compatibility: Requires bash, curl and jq. kubectl is needed only for tenants of the multi-tenant control plane. The headscale binary is needed only for CLI access.
metadata:
  author: GQAdonis
  version: "0.1.0"
---

# Connect to headscale

Every other headscale skill needs a target and a way to authenticate. Settle both here, once, then reuse them.

## 1. Choose the access path

| Situation                                                    | Use                                                         |
| ------------------------------------------------------------ | ----------------------------------------------------------- |
| You have a shell on the machine that runs headscale          | Local CLI: `scripts/hs-cli -- <subcommand>`                 |
| You have an API key and the server's URL                     | HTTP API: `scripts/hs-api --url <url> --key-file <file> ...` |
| The server is a tenant of the multi-tenant control plane     | `scripts/hs-api --tenant <name> ...` or `scripts/hs-cli --tenant <name> -- ...` |
| A tool expects the Tailscale API (Terraform, tscli)          | v2 API; see the `headscale-tailscale-api` skill             |
| The `headscale` MCP server is connected                      | Its tools; pass `tenant` for a tenant, otherwise it uses its configured server |

Set the target once per session so later calls stay short:

```sh
export HEADSCALE_URL=https://headscale.example.com
export HEADSCALE_API_KEY_FILE=$HOME/.config/headscale/api.key   # mode 0600
# or, for a tenant:
export HEADSCALE_TENANT=acme
```

## 2. Detect the version

```sh
scripts/hs-api --no-auth GET /version        # recent versions; 404 on old ones
scripts/hs-cli -- version                    # any version, local or in a tenant pod
```

The version decides which commands exist. Read [references/versions.md](references/versions.md) before using a command
on a server older than 0.30. Older servers serve `/api/v1` through grpc-gateway, with different error shapes and some
different bodies; the v2 API and the MCP server need 0.30 or later. When in doubt on an old server, use the CLI.

## 3. Check access

```sh
scripts/hs-api --no-auth GET /health         # is the server up
scripts/hs-api GET /api/v1/user              # does the key work
```

HTTP 401 means the key is wrong, expired or missing. HTTP 404 on `/api/v1/...` from a server that answers `/health`
usually means a proxy in front that does not forward the API path.

## Handling keys

- Never print an API key, pre-auth key or OAuth secret, and never put one on a command line.
- Options go before the method (`hs-api --tenant acme GET /api/v1/node`) or before `--` (`hs-cli --tenant acme -- ...`).
  A flag beats the environment, so `--url` overrides an exported `HEADSCALE_TENANT`.
- `hs-api` refuses plain `http://` to anything but loopback unless given `--insecure-http`.
- Keep keys in files with mode 0600 and pass the file path. `hs-api` sends the key to curl on stdin.
- When a command creates a key, add `--secret-out <file> <jq path>` so the value goes to a file and the output is redacted.
- To create the first API key on a new server, run on the server:
  `scripts/hs-cli --secret-out ./api.key . -- apikeys create --expiration 90d`. The command prints the key as one JSON
  string, so the jq path is `.`.
- Delete key files when the task is done.

## Tenants

A tenant's hostname is in `status.hostname` of its `Tenant` object and its admin key is in Secret `headscale-admin` in
namespace `tenant-<name>`. `--tenant <name>` resolves both. Use `--context <kube-context>` or `KUBECTL_CONTEXT` when the
cluster is not the current context. With `--base-domain <domain>` (or `HEADSCALE_BASE_DOMAIN`) the script also requires
the hostname to be exactly `<name>.<domain>`; set it when you know the domain. The namespace and Secret name are always
derived from the tenant name, never read from the Tenant's status. Tenants are managed with the `headscale-tenancy`
skills.

## Scripts

- `scripts/hs-api`: authenticated HTTP calls. Run `scripts/hs-api --help`.
- `scripts/hs-cli`: the headscale CLI, locally, remotely or inside a tenant pod. Run `scripts/hs-cli --help`.
