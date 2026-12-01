# Listing text

Ready-to-paste text for the public directories. Nothing here has been submitted. Check each form's current fields
before pasting; the directories change them.

## Common

- **Name:** Headscale
- **Repository:** https://github.com/GQAdonis/headscale
- **Documentation:** https://gqadonis.github.io/headscale/ref/integration/agent-skills/
- **License:** BSD-3-Clause
- **Category:** DevOps / Infrastructure / Networking
- **Keywords:** headscale, tailscale, wireguard, vpn, mesh network, kubernetes, multi-tenant, operator, mcp

**One line (under 100 characters)**

> Administer headscale and its multi-tenant control plane: tenants, devices, keys, policy, routes.

**Short description (under 300 characters)**

> Skills, commands and an MCP server for running headscale, the open-source Tailscale control server. Create and manage
> isolated tenant tailnets on Kubernetes, join devices, mint keys, manage policy, routes, DNS and relays. Keys never
> appear in the conversation.

**Long description**

> Headscale is the open-source, self-hosted implementation of the Tailscale control server. These plugins teach an AI
> agent to run it.
>
> `headscale-admin` covers any headscale server, including versions before 0.30: connecting and detecting the version,
> users, devices, pre-auth keys, API keys and OAuth clients, the access policy, subnet routers and exit nodes, DNS,
> relays, OIDC, upgrades and the Tailscale-compatible API used by Terraform.
>
> `headscale-tenancy` covers the multi-tenant control plane: one Kubernetes object per customer creates a dedicated
> headscale with its own hostname, database and address range. The skills create tenants, join devices, suspend,
> upgrade and delete tenants, operate the shared relay and diagnose failures from the tenant's conditions.
>
> Safety is built in. New keys go to private files, never the transcript. Destructive actions need the target's name
> repeated. Every skill reads the current state first and says what it will change.

**Example prompts**

- "Create a tenant called acme and join this laptop to it."
- "Which devices in the acme tenant are offline?"
- "Mint a reusable key for the CI runners that expires in one hour."
- "Why is tenant globex not Ready?"
- "Set up a subnet router for 10.20.0.0/24."
- "Validate this ACL before I apply it."

## Claude plugin directory

Submit at https://claude.ai/directory/manage. One entry per plugin (`headscale-admin`, `headscale-tenancy`,
`headscale-mcp`), each using the common text with the plugin's own description from its `.claude-plugin/plugin.json`.

Install command to quote:

```sh
claude plugin marketplace add GQAdonis/headscale
claude plugin install headscale-admin@headscale
```

## Codex and ChatGPT plugin directory

Submit through OpenAI's plugin submission portal (https://developers.openai.com/plugins/deploy/submission). The plugin
manifests are the root `plugin.json` of each plugin directory. Install command to quote:

```sh
codex plugin marketplace add GQAdonis/headscale
```

## skills.sh

skills.sh has no submission form. A skill appears and is ranked once people install it with the `skills` CLI. Use this
command wherever the skills are announced:

```sh
npx skills add https://github.com/GQAdonis/headscale/tree/main/agent-skills/headscale-admin
npx skills add https://github.com/GQAdonis/headscale/tree/main/agent-skills/headscale-tenancy
```

## GitHub

Suggested repository topics: `headscale`, `tailscale`, `agent-skills`, `claude-code-plugin`, `codex-plugin`,
`mcp-server`, `kubernetes-operator`, `multi-tenancy`.

## Before submitting

- [x] The branch is merged to `main`; the install commands resolve against the default branch (2026-12-01).
- [ ] `agent-skills/hack/validate.py` passes.
- [ ] `claude plugin validate .` passes and both plugins install from a clean machine.
- [ ] A release tagged `mcp-v0.1.0` exists if the MCP plugin is listed. None is published yet; pushing the tag runs
      `.github/workflows/agent-skills.yml`, which builds and attests the binaries.
- [ ] One screenshot or short recording per plugin: creating a tenant and joining a device; listing devices and minting
      a key.
