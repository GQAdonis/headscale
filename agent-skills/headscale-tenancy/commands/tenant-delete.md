---
description: Delete a tenant after showing what will be destroyed and getting explicit confirmation
argument-hint: "NAME [--context CTX]"
---

Use the `tenant-lifecycle` skill to delete this tenant: $ARGUMENTS

This is irreversible. First show the tenant's status and how many devices it has. State that it stops within seconds, that its data is kept until the purge time and is then destroyed, and that the deletion cannot be cancelled. Ask the user to confirm by typing the tenant's name. Only then run the delete with `--confirm <name>`, and report the purge time. If the user does not type the exact name, stop.
