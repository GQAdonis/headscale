# AI agent skills

This fork ships skills, commands and an MCP server that let an AI coding agent administer headscale and the
[multi-tenant control plane](../../multi-tenancy/index.md). The skills follow the [Agent Skills](https://agentskills.io)
specification and are packaged as plugins for Claude Code and Codex. They live in `agent-skills/`.

## What they cover

| Plugin              | For                                         | Skills                                                                                 |
| ------------------- | ------------------------------------------- | -------------------------------------------------------------------------------------- |
| `headscale-admin`   | Any headscale server, including before 0.30 | Connect, users, nodes, keys, policy, routes, DNS, DERP, server, clients, Tailscale API |
| `headscale-tenancy` | The multi-tenant control plane              | Create a tenant, lifecycle, access, install, shared relay, troubleshooting             |
| `headscale-mcp`     | Clients that use MCP tools                  | Registers the `headscale-mcp` server                                                   |

Ask in plain language once they are installed, for example "create a tenant called acme and join this laptop to it",
"which devices are offline", or "why is tenant globex not Ready".

## Install

=== "Claude Code"

    ```sh
    claude plugin marketplace add GQAdonis/headscale
    claude plugin install headscale-admin@headscale
    claude plugin install headscale-tenancy@headscale
    ```

=== "Codex"

    ```sh
    codex plugin marketplace add GQAdonis/headscale
    ```

    Then install the plugins from `/plugins`.

=== "OpenCode"

    From a checkout of the repository:

    ```sh
    agent-skills/opencode/install.sh
    ```

=== "Other clients"

    ```sh
    npx skills add https://github.com/GQAdonis/headscale/tree/main/agent-skills/headscale-admin
    npx skills add https://github.com/GQAdonis/headscale/tree/main/agent-skills/headscale-tenancy
    ```

## Requirements

`bash`, `curl` and `jq`; `kubectl` with cluster-administrator access for tenants; the Tailscale client on any device
being joined. The `headscale` binary is needed only for local CLI access.

## Safety

- A new key is written to a private file and only its path is reported. Keys do not appear in the conversation.
- Deleting a tenant (in the scripts and the MCP server), or a user or device (in the MCP server), needs a confirmation
  that names the target. It catches a wrong target, not an instruction planted in data the agent read.
- Every skill reads the current state before it changes anything.

!!! warning "The agent acts with your access"

    The skills run `kubectl` and call the headscale API with the credentials of the person running the agent. Review
    what the agent proposes before approving a change, as you would a colleague's command.

## MCP server

The skills work with their bundled scripts alone. The optional `headscale-mcp` server exposes the same operations as
typed tools. It needs headscale 0.30 or later. No release has been published yet; build it from a checkout:

```sh
cd controlplane
go build -o headscale-mcp ./cmd/headscale-mcp
```

Put the binary on `PATH`, then install the `headscale-mcp` plugin (Claude Code, Codex) or add the `mcp` block from
`agent-skills/opencode/opencode.example.json` (OpenCode).

By default the server leaves out its most powerful writes: changing a tenant's image, replacing the policy, approving
routes and creating API keys or OAuth clients. `--allow-privileged-writes` adds them. `--read-only` removes every tool
that changes something. `agent-skills/README.md` lists all flags.

## More

`agent-skills/README.md` lists every skill and command and explains how to change them.
