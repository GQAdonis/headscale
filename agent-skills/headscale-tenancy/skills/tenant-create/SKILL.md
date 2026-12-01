---
name: tenant-create
description: Creates a new tenant, an isolated headscale tailnet with its own hostname, database and address range, on the headscale multi-tenant control plane, then confirms it is reachable and ready for its first device. Use when the user asks to "create a tenant", "add a customer tailnet", "provision a new headscale instance", "onboard a customer", "set up a tailnet for a team", or names a tenant that does not exist yet.
license: BSD-3-Clause
compatibility: Requires bash, curl, jq and kubectl with cluster-administrator access to the cluster that runs the headscale control-plane operator.
metadata:
  author: GQAdonis
  version: "0.1.0"
---

# Create a tenant

A tenant is one cluster-scoped `Tenant` object. The name is the only input; the operator derives everything else and
builds a dedicated headscale for it in a few minutes.

## Steps

1. **Pick the kubectl context.** Pass `--context <name>` to every script call, or set `KUBECTL_CONTEXT`. Confirm with the
   user which cluster is meant when more than one context exists.

2. **Validate the name.**

   ```sh
   scripts/tenant check-name acme
   ```

   Lowercase DNS label, at most 40 characters, not one of `derp`, `api`, `ts`, `www`, `auth`, `admin`, `controlplane`.
   The name becomes the public hostname and cannot be changed later.

3. **Check the hostname is free and resolves to the Gateway.**

   ```sh
   scripts/tenant list
   dig +short acme.<base-domain>
   ```

   The base domain is the one in other tenants' hostnames (or the operator's `--base-domain`). With a wildcard DNS
   record nothing needs adding. Without one, ask the user to create the record before continuing; the tenant becomes
   Ready without it but no device can reach it.

   On a Gateway shared with other applications, a tenant named like an existing hostname there never receives traffic.
   List the hostnames already in use, on listeners and on routes, and refuse a clash:

   ```sh
   kubectl get gateway -A -o jsonpath='{range .items[*].spec.listeners[*]}{.hostname}{"\n"}{end}' | sort -u
   kubectl get httproute -A -o jsonpath='{range .items[*].spec.hostnames[*]}{@}{"\n"}{end}' | sort -u
   ```

4. **Create and wait.**

   ```sh
   scripts/tenant create acme
   ```

   It applies the object, waits up to ten minutes for `Ready`, and prints the status. If it is not Ready, the output
   names the failing condition and reason; look it up with the `tenancy-troubleshoot` skill.

5. **Confirm from outside the cluster.**

   ```sh
   scripts/tenant health acme            # expect 200
   ```

6. **Report** the hostname, the address ranges and where the first key is, without printing any key:
   - login server: `https://<status.hostname>`
   - first pre-auth key: Secret `tenant-preauth` in namespace `tenant-<name>`, field `preauth-key`, single-use

   Join the first device with the `tenant-access` skill.

MCP tools, when the `headscale` server is connected: `tenant_create`, `tenant_get`, `tenants_list`.

## What gets created

Namespace `tenant-<name>` with one headscale pod, its Service, route, network policies and Secrets; database and role
`hs_<name>`; an IPv4 `/22` and an IPv6 `/64` no other tenant has.

## Rules

- Creating a tenant consumes one of about four thousand address slots and one set of database connections. It is not
  free to undo: deleting a tenant holds its slot for the grace period plus the quarantine (37 days by default).
- Never create a tenant to "test something" on a production cluster without saying that it will exist for that long.
- A tenant has no access policy: every device in it can reach every other. Use separate tenants for groups that must
  not reach each other.
- Do not print or copy the admin key or pre-auth key into the conversation.
