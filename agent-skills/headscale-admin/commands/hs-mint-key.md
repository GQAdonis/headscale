---
description: Create a pre-auth key for joining a device, written to a private file
argument-hint: "[--tenant NAME] [reusable|ephemeral] [expiry] [tags]"
---

Use the `headscale-keys` skill to create one pre-auth key. Arguments: $ARGUMENTS

Defaults when not stated: single-use, not ephemeral, valid for one hour, owned by the only user if there is exactly one (otherwise ask which user).

Write the key to a new mode-0600 file in the current directory with `--secret-out`, and report only the file path, the key's id, its type and its expiry. Never print the key. End with the exact `tailscale up` command that uses `--auth-key file:<path>`.
