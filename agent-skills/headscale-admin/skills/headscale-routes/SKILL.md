---
name: headscale-routes
description: Sets up and approves headscale subnet routers and exit nodes, so tailnet devices can reach networks and machines that cannot run a Tailscale client, or send all traffic through a chosen device. Use when the user asks to "advertise a route", "approve routes", "set up a subnet router", "reach the office LAN", "add an exit node", "route all traffic through", "routes are not working", or "connect endpoints that cannot run tailscale".
license: BSD-3-Clause
compatibility: Requires bash, curl and jq; kubectl for tenants; the headscale binary for CLI access. The router device runs a Tailscale client.
metadata:
  author: GQAdonis
  version: "0.1.0"
---

# Headscale routes and exit nodes

A subnet router is one joined device that forwards traffic to a network behind it. An exit node is one that forwards
everything. Both need three things: the device advertises, an administrator (or the policy) approves, and the other
devices accept.

Set the target first (see the `headscale-connect` skill). For a tenant, put `--tenant <name>` before the method
(`hs-api`) or before `--` (`hs-cli`).

## 1. Advertise, on the router device

```sh
# Linux: enable forwarding first
echo 'net.ipv4.ip_forward = 1' | sudo tee /etc/sysctl.d/99-tailscale.conf
echo 'net.ipv6.conf.all.forwarding = 1' | sudo tee -a /etc/sysctl.d/99-tailscale.conf
sudo sysctl -p /etc/sysctl.d/99-tailscale.conf

sudo tailscale set --advertise-routes=10.20.0.0/24      # subnet router
sudo tailscale set --advertise-exit-node                # exit node
```

## 2. Approve

See what is advertised and what is approved:

```sh
scripts/hs-cli -- nodes list-routes
scripts/hs-api GET /api/v1/node/7 | jq '.node | {availableRoutes, approvedRoutes, subnetRoutes}'
```

Approving **sets** the node's whole approved list. Include every route it should keep; an empty list clears them all.

```sh
scripts/hs-cli -- nodes approve-routes --identifier 7 --routes 10.20.0.0/24
scripts/hs-cli -- nodes approve-routes --identifier 7 --routes 0.0.0.0/0,::/0      # exit node
scripts/hs-api POST /api/v1/node/7/approve_routes '{"routes":["10.20.0.0/24"]}'
```

MCP tool: `node_approve_routes`, available when the server runs with `--allow-privileged-writes`.

To approve automatically, add `autoApprovers` to the policy (see the `headscale-policy` skill). That needs a policy the
server can load; tenants of the multi-tenant control plane have none, so approve by hand there.

## 3. Accept, on the other devices

```sh
sudo tailscale set --accept-routes                       # Linux does not accept routes by default
sudo tailscale set --exit-node=<router name or ip>       # to use an exit node
```

## Checks

- `tailscale status` on a client shows the router; `tailscale ping <host behind the router>` should answer.
- If a policy exists, it must allow the source to reach the subnet (`dst: ["10.20.0.0/24:*"]`) or, for an exit node,
  `autogroup:internet:*`.
- The machines behind the router need a return path: either the router masquerades (the default on Linux) or their
  gateway routes the tailnet range back to the router.

## Rules

- Do not approve a subnet that overlaps the tailnet's own range (`100.64.0.0/10`, or a tenant's `/22`) or the local
  network of the client devices; traffic would be misrouted.
- From 0.30 a prefix with host bits set (`10.20.0.5/24`) is rejected. Use the network address.
- Two routers may advertise the same prefix for failover; headscale picks one as primary and switches when it goes
  offline.
- Confirm before approving `0.0.0.0/0` and `::/0`: it lets other devices send all their traffic through that node.

## Old and new

On 0.25 and earlier, routes were approved with `headscale routes enable -r <route-id>`. From 0.26 they belong to the
node, as above. See [references/versions.md](references/versions.md). Full reference:
<https://headscale.net/stable/ref/routes/>.
