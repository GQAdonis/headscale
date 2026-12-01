---
description: Join this machine to a headscale server and verify the connection
argument-hint: "[--tenant NAME | URL] [hostname]"
---

Use the `headscale-clients` skill to join the machine this session runs on to the headscale target. Arguments: $ARGUMENTS

Before changing anything, say what will happen (the Tailscale client is started or reconfigured, routing and DNS on this machine change) and wait for a yes. Get a single-use key with the `headscale-keys` skill, written to a file. Join with `--auth-key file:<path>`, delete the key file, then verify with `tailscale status`, `tailscale ip -4` and `tailscale netcheck`. Report the address, the relay in use and anything not verified.
