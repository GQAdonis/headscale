---
description: Suspend or resume a tenant
argument-hint: "NAME [resume] [--context CTX]"
---

Use the `tenant-lifecycle` skill. Arguments: $ARGUMENTS

If the arguments include `resume`, resume the tenant and wait for Ready. Otherwise suspend it: first show its current status and state plainly that suspending stops its control plane and new relay connections but does not cut devices that already reach each other; wait for a yes; then suspend and show the resulting conditions.
