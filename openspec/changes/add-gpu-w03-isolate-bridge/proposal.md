## Why

Tenant membership alone cannot restrict one worker to one application.

## What Changes

- Headscale fork and bridge. Implement a disposable tenant recipe, one-use ephemeral enrollment, fixed private listener, mutual authentication and peer removal.
- Track [W03](https://github.com/GQAdonis/headscale/issues/13) against the W00 revision without altering installed builds.

## Impact

GQAdonis/headscale at `64f6c1bb509d51f964155ce435178d81fbd1603f`. Prerequisites — W00. [W00](https://github.com/Prometheus-AGS/prometheus-throughline/issues/14)
This is a planning delta. No authority to provision, deploy or publish is embedded here.
