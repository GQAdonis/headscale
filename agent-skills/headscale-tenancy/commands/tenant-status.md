---
description: Show the state of one tenant, or of all tenants, with any failing condition explained
argument-hint: "[NAME] [--context CTX]"
---

Use the `tenancy-troubleshoot` skill to report tenant state. Arguments: $ARGUMENTS

With a name: run the tenant status script, then explain any condition that is not `True` using the reasons reference. Without a name: list all tenants and point out those that are not Ready, suspended or being deleted. This is read-only: change nothing.
