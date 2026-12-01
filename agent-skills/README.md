# Headscale agent skills

Skills, commands and an MCP server that let an AI coding agent administer [headscale](https://headscale.net) and the
multi-tenant control plane in this repository. They follow the [Agent Skills](https://agentskills.io) specification, so
they work in any client that reads `SKILL.md`, and they are packaged as plugins for Claude Code and Codex.

## What is here

| Plugin              | For                                          | Contents                             |
| ------------------- | -------------------------------------------- | ------------------------------------ |
| `headscale-admin`   | Any headscale server, old or new             | 11 skills, 4 commands                |
| `headscale-tenancy` | The multi-tenant control plane on Kubernetes | 6 skills, 4 commands                 |
| `headscale-mcp`     | Clients that use MCP tools                   | Registers the `headscale-mcp` server |

**`headscale-admin`**

| Skill                     | Use it to                                                         |
| ------------------------- | ----------------------------------------------------------------- |
| `headscale-connect`       | Pick the access path, detect the version, load credentials safely |
| `headscale-users`         | Create, list, rename and delete users                             |
| `headscale-nodes`         | List, register, rename, tag, expire and delete devices            |
| `headscale-keys`          | Mint and revoke pre-auth keys, API keys and OAuth clients         |
| `headscale-policy`        | Read, validate and change the access policy                       |
| `headscale-routes`        | Set up subnet routers and exit nodes                              |
| `headscale-dns`           | Configure MagicDNS, split DNS and extra records                   |
| `headscale-derp`          | Configure and debug relays                                        |
| `headscale-server`        | Configure, back up and upgrade the server; OIDC and TLS           |
| `headscale-clients`       | Join devices on every platform and fix client problems            |
| `headscale-tailscale-api` | Use the Tailscale-compatible v2 API and the Terraform provider    |

**`headscale-tenancy`**

| Skill                  | Use it to                                          |
| ---------------------- | -------------------------------------------------- |
| `tenant-create`        | Create a tenant and confirm it is reachable        |
| `tenant-lifecycle`     | Suspend, resume, upgrade and delete tenants        |
| `tenant-access`        | Get keys for a tenant, join devices, administer it |
| `tenancy-install`      | Install, deploy and configure the control plane    |
| `tenancy-relay`        | Operate the shared relay                           |
| `tenancy-troubleshoot` | Diagnose a tenant or a device that is not working  |

**Commands:** `hs-doctor`, `hs-nodes`, `hs-mint-key`, `hs-join`, `tenant-new`, `tenant-status`, `tenant-suspend`,
`tenant-delete`.

## Install

### Claude Code

```sh
claude plugin marketplace add GQAdonis/headscale
claude plugin install headscale-admin@headscale
claude plugin install headscale-tenancy@headscale
```

Skills load on their own when a request matches. Commands are namespaced, for example `/headscale-tenancy:tenant-new acme`.

### Codex

```sh
codex plugin marketplace add GQAdonis/headscale
```

Then open `/plugins`, choose the Headscale marketplace and install the plugins.

### OpenCode

OpenCode reads skills and commands from plain directories. From a checkout of this repository:

```sh
agent-skills/opencode/install.sh                    # all projects
agent-skills/opencode/install.sh --project .        # this project only
```

Or point OpenCode at the directories in `opencode.json`; see `opencode/opencode.example.json`.

### Any other client

```sh
npx skills add https://github.com/GQAdonis/headscale/tree/main/agent-skills/headscale-admin
npx skills add https://github.com/GQAdonis/headscale/tree/main/agent-skills/headscale-tenancy
```

Point at these two directories, not at the repository root. The repository also carries unrelated skills used for its
own development.

### The MCP server (optional)

The skills work with their bundled scripts alone. The MCP server adds typed tools for the same operations.

1. Get the binary. No release has been published yet, so build it from a checkout:
   `go build -o headscale-mcp ./cmd/headscale-mcp` in `controlplane/`, then put it on `PATH`. Once a release tagged
   `mcp-v*` exists, you can instead download `headscale-mcp-<os>-<arch>` from it, check it with
   `gh attestation verify <file> --repo GQAdonis/headscale`, and rename it to `headscale-mcp`.
2. Register it:
   - Claude Code: `claude plugin install headscale-mcp@headscale`
   - Codex: install the `headscale-mcp` plugin from `/plugins`
   - OpenCode: merge the `mcp` block of `opencode/opencode.example.json` into `opencode.json`

It needs headscale 0.30 or later; older servers are covered by the scripts. It is built against this repository's
`gen/client/v1`, which tracks upstream's `main`: rebuild it after an upstream sync.

| Flag                                | Default | Effect                                                                                                                                                                      |
| ----------------------------------- | ------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `--read-only`                       | off     | Register only tools that change nothing.                                                                                                                                    |
| `--allow-privileged-writes`         | off     | Also register `tenant_set_image`, `policy_set`, `node_approve_routes`, `apikey_create` and `oauth_client_create`. Each can hand broad access to whoever controls the agent. |
| `--allowed-image-repositories`      | empty   | Where `tenant_set_image` may take an image from; empty means the tenant's current repository.                                                                               |
| `--base-domain`                     | empty   | Require a tenant's hostname to be exactly `<name>.<domain>`.                                                                                                                |
| `--headscale-url`, `--api-key-file` | none    | A direct target for a headscale that is not a tenant.                                                                                                                       |
| `--insecure-http`                   | off     | Allow a non-loopback `http://` direct target.                                                                                                                               |
| `--context`, `--kubeconfig`         | current | Which cluster holds the tenants.                                                                                                                                            |

Add flags to the `args` array of the MCP configuration (`.mcp.json` in the `headscale-mcp` plugin, or your client's
own MCP settings).

## How the skills stay safe

- **Keys never reach the conversation.** A new key is written to a mode-0600 file and only the path is reported. Keys
  are passed to curl on stdin, not on a command line. The MCP server returns no key values.
- **Creating a key requires a file.** The scripts refuse to create a key without `--secret-out`, and redact any `key`
  field they print.
- **Destructive MCP tools need the target named.** `tenant_delete`, `user_delete`, `node_delete`, `apikey_expire` and
  `oauth_client_delete` take a `confirm` that must match the target, and `tenant delete` in the scripts needs
  `--confirm <name>`. This catches a wrong target; it does not stop an agent that follows instructions planted in data
  it read (a node name, an error message). Approve every change yourself.
- **The most powerful writes are off by default** in the MCP server; see `--allow-privileged-writes` above.
- **Targets are checked.** A tenant's namespace and admin Secret are derived from its name, never read from its status,
  and its hostname must start with `<name>.`.
- **Read first.** Every skill reads the current state before changing it and says what will change.
- **Honest limits.** Where the control plane does not support something (a per-tenant policy, cancelling a deletion),
  the skill says so instead of improvising.

## Requirements

`bash`, `curl` and `jq` for every skill; `kubectl` for tenants; the `headscale` binary only for local CLI access; the
Tailscale client on devices being joined.

## Developing

Shared scripts live in `lib/` and are copied into each skill that calls them, because a skill must work on its own.
Edit `lib/`, then:

```sh
agent-skills/hack/sync.sh          # refresh the copies
agent-skills/hack/validate.py      # specification, manifests, links, scripts, no secrets
```

Bump `version` in the plugin manifests and the skills' `metadata` together when behaviour changes.

## License

BSD-3-Clause, the same as headscale.
