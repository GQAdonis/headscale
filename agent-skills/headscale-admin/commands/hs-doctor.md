---
description: Check that a headscale server is reachable, which version it runs and that the credentials work
argument-hint: "[--tenant NAME | URL]"
---

Use the `headscale-connect` skill to check the headscale target given here: $ARGUMENTS

If no target is given, use the one already set in the environment (`HEADSCALE_TENANT`, or `HEADSCALE_URL` with `HEADSCALE_API_KEY_FILE`); if none is set, ask which server is meant.

Report, in this order: whether `/health` answers, the server version, whether the API key is accepted, and the number of users and nodes. Do not print any key. If something fails, say which step and the most likely cause; change nothing.
