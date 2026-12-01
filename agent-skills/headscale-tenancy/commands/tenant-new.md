---
description: Create a tenant on the headscale multi-tenant control plane and confirm it is reachable
argument-hint: "NAME [--context CTX]"
---

Use the `tenant-create` skill to create this tenant: $ARGUMENTS

Validate the name, check for a hostname clash and for DNS, then state the cluster (kubectl context) and the name and wait for a yes before creating. After it is Ready, check `/health` from outside and report the login server URL, the address ranges and where the first pre-auth key is stored. Do not print any key.
