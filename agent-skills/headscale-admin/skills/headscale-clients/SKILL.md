---
name: headscale-clients
description: Joins Linux, macOS, Windows, iOS, Android and container devices to a headscale server with the Tailscale client, verifies the connection, and fixes client-side failures. Use when the user asks to "join this machine to headscale", "connect my laptop", "tailscale up with a custom server", "add my phone", "the device will not connect", "authkey already used", "tailscale cannot reach the control server", or "check that this device works". For a tenant of the multi-tenant control plane, tenant-access has the tenant-specific steps.
license: BSD-3-Clause
compatibility: Requires the Tailscale client (v1.84.0 or later for headscale 0.30) on the device being joined.
metadata:
  author: GQAdonis
  version: "0.1.0"
---

# Join devices to headscale

A device needs two things: the server's URL and a way to authenticate, either a pre-auth key (no browser needed) or an
interactive login an administrator approves.

## Join with a pre-auth key

Get a key with the `headscale-keys` skill; it arrives as a file path. Pass the file, never the value:

```sh
sudo tailscale up --login-server https://headscale.example.com \
  --auth-key "file:/path/to/device.key" --hostname laptop-1
```

Delete the key file afterwards.

| Platform        | How                                                                                                  |
| --------------- | ---------------------------------------------------------------------------------------------------- |
| Linux           | The command above.                                                                                   |
| macOS (CLI)     | The command above. With Homebrew, start the daemon first: `sudo brew services start tailscale`.      |
| macOS (app)     | Open `<server url>/apple` and follow it, or hold Option, click the menu-bar icon and set the custom login server. |
| Windows         | The command above in an elevated prompt, or follow `<server url>/windows`.                           |
| iOS             | Settings, Tailscale, "Alternate Coordination Server URL"; then sign in from the app.                  |
| Android         | In the app's menu choose "Use an alternate server", enter the URL, then sign in.                      |
| Container       | `TS_AUTHKEY=file:/run/secrets/key`, `TS_EXTRA_ARGS=--login-server=<url>` on `tailscale/tailscale`.   |

Mobile apps log in interactively; approve the login with the `headscale-nodes` skill.

## Join interactively

```sh
sudo tailscale up --login-server https://headscale.example.com
```

The client prints a URL. With OIDC the user signs in there. Without OIDC the page shows a command for an administrator;
see "Interactive logins" in the `headscale-nodes` skill.

## Verify

```sh
tailscale status            # this device and its peers
tailscale ip -4             # this device's tailnet address
tailscale netcheck          # relay reachability and whether UDP works
tailscale ping <peer>       # direct, or "via DERP(<region>)"
```

One device alone proves registration, addressing and relay reachability. Proving traffic needs a second device.

## Common failures

| Symptom                                           | Cause and fix                                                                                   |
| ------------------------------------------------- | ----------------------------------------------------------------------------------------------- |
| `invalid pre auth key`                            | Wrong or truncated value, a key of another server, or it expired. Mint a new one.               |
| `authkey already used`                            | The key was single-use. Mint another, or a reusable one for several devices.                    |
| `tailscale up` hangs, log shows control dial errors | The server is unreachable, or a proxy in front does not pass the `/ts2021` protocol upgrade. Check `curl <url>/health`, then the proxy. |
| Certificate error                                 | The server's certificate is not trusted by the device. Use a publicly trusted certificate.      |
| After `tailscale down`, `tailscale up` refuses    | Repeat the same `--login-server`; the client will not silently change servers.                  |
| Joined, but peers unreachable                     | A policy blocks it (see `headscale-policy`), or no relay works (see `headscale-derp`).           |
| Names do not resolve                              | MagicDNS is off or the device runs with `--accept-dns=false` (see `headscale-dns`).              |
| Client too old                                    | headscale 0.30 needs Tailscale v1.84.0 or later.                                                 |

## Use one device with two servers

A client is in one tailnet at a time. Add a second profile and switch:

```sh
sudo tailscale login --login-server https://other.example.com --auth-key "file:/path/to/other.key"
tailscale switch --list
tailscale switch <profile>
```

## Remove a device

On the device: `sudo tailscale logout`. Then delete the node on the server with the `headscale-nodes` skill; logging out
alone leaves the node record behind.

## Rules

- Keep keys out of shell history and process lists: use `--auth-key file:<path>`.
- Installing the Tailscale client or starting its daemon changes the machine; say so and get a yes first.
- Joining a device changes its routing and, by default, its DNS. Mention `--accept-dns=false` and `--accept-routes` when
  the device is one someone depends on.
