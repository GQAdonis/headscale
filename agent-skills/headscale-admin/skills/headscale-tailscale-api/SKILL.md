---
name: headscale-tailscale-api
description: Drives headscale through its Tailscale-compatible v2 API, so tools built for Tailscale work unchanged, including the Terraform and OpenTofu provider, tscli, the Go client and the Kubernetes operator. Covers OAuth clients, scopes, token exchange and the device, key, ACL and settings endpoints. Use when the user asks to "manage headscale with Terraform", "use the Tailscale provider with headscale", "tailscale API on headscale", "OAuth client for headscale", "api/v2", or to automate headscale from CI.
license: BSD-3-Clause
compatibility: Requires headscale 0.30 or later. Uses bash, curl and jq; Terraform or OpenTofu for the provider examples.
metadata:
  author: GQAdonis
  version: "0.1.0"
---

# The Tailscale-compatible API (v2)

From 0.30 headscale serves `/api/v2`, a copy of Tailscale's API. Use it when a tool already speaks that API. For
administration by hand, the v1 API and the CLI are simpler; see the other headscale skills.

- The tailnet name in paths is always `-`.
- Specification at `/api/v2/openapi.yaml` (or `.json`), interactive documentation at `/api/v2/docs`.
- Errors use Tailscale's shape `{message, data, status}`.

## Authenticate

| Credential                 | Access                              | Use for                          |
| -------------------------- | ----------------------------------- | -------------------------------- |
| Admin API key              | Everything                          | A quick test                     |
| OAuth client               | Only its scopes and tags, 1-hour tokens | Terraform, CI, anything long-lived |

Create an OAuth client with the `headscale-keys` skill. Give it the narrowest scopes that work.

Admin key, through the bundled script:

```sh
scripts/hs-api GET /api/v2/tailnet/-/devices
```

OAuth token exchange. The client ID and secret are read from files and reach curl on stdin, so neither is on a command
line:

```sh
( umask 077
  printf 'user = "%s:%s"\n' "$(cat ./oauth.id)" "$(cat ./oauth.secret)" |
    curl -sS --max-time 30 --config - -d grant_type=client_credentials \
      https://headscale.example.com/api/v2/oauth/token | jq -r .access_token > ./token )
```

Prefer letting the tool do the exchange; Terraform and tscli both accept the client ID and secret directly.

## Endpoints

| Area      | Paths                                                                                                   |
| --------- | ------------------------------------------------------------------------------------------------------- |
| Devices   | `GET /tailnet/-/devices`, `GET/DELETE /device/{id}`, `POST /device/{id}/authorized`, `/name`, `/tags`, `/expire`, `/key` |
| Routes    | `GET/POST /device/{id}/routes`                                                                          |
| Keys      | `GET/POST /tailnet/-/keys`, `GET/DELETE /tailnet/-/keys/{id}` (auth keys and OAuth clients)             |
| Policy    | `GET/POST /tailnet/-/acl`, `POST /tailnet/-/acl/validate`                                               |
| Users     | `GET /tailnet/-/users`, `GET /users/{id}`                                                               |
| Settings  | `GET/PATCH /tailnet/-/settings`                                                                         |
| Updates   | `POST /device/{id}/update-client`, `GET /device/{id}/update-status`                                     |

All under `/api/v2`. Each operation's required scope is in the OpenAPI document as `x-required-scope`.

## Terraform or OpenTofu

```hcl
provider "tailscale" {
  base_url            = "https://headscale.example.com"
  tailnet             = "-"
  oauth_client_id     = var.headscale_oauth_client_id
  oauth_client_secret = var.headscale_oauth_client_secret
}
```

Pass the two variables through the environment (`TF_VAR_...`) or a secret store; never commit them. Start with a
read-only client (`all:read`) and `terraform plan`, then widen the scopes to what the resources need.

## Rules

- Not everything Tailscale's API has exists here. A 404 on a documented Tailscale endpoint means headscale does not
  implement it; check `/api/v2/openapi.yaml` first.
- Writing the ACL through v2 needs the server in `policy.mode: database`. Validate with `/acl/validate` before posting.
- A deleted OAuth client stops minting tokens; tokens already issued last up to an hour.
- Each client keeps at most 1,000 tokens; let tools reuse a token for its lifetime.
- The same confirmation rules apply as in the other skills: confirm before deleting devices or keys, never print a secret.

Servers before 0.30 have no v2 API; see [references/versions.md](references/versions.md).
