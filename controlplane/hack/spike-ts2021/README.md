# Spike 4.1: `/ts2021` through Envoy Gateway

OpenSpec change `route-tenant-hostnames`, task 4.1. Spec requirement
"Control protocol upgrade passes through".

Under VLBV this spike was not run while the code was written. The
configuration comes from documentation and source research (see
`openspec/changes/route-tenant-hostnames/design.md`, "Spike outcome and stop
rule"). The boundary run executes `run.sh`, which proves it with a stock
headscale and a real tailscale client before any tenant scenario (SC-1..SC-7)
relies on it.

## What it proves

1. Envoy Gateway v1.9.3, configured by `deploy/components/gateway` exactly as
   shipped (nothing spike-specific in the Gateway, policies or certificate),
   programs `upgrade_configs` with `websocket` and `tailscale-control-protocol`
   on the tenant route.
2. A stock tailscale client (`tailscale up --login-server
   https://spike.know-me.tools` with a pre-auth key), trusting only the dev
   CA, registers through the Gateway and shows `online: true` in
   `headscale nodes list`.
3. Because the Gateway has no `:80` listener, the client's port-80 Noise
   attempt fails and the registration uses `:443`. That is the TLS +
   HTTP/1.1 Upgrade path that production uses.
4. Host isolation at the Gateway: `spike.know-me.tools/health` answers 200
   and `nosuch.know-me.tools/health` answers 404.
5. Optional (`SPIKE_SOAK=1200`): the upgraded connection survives 20 minutes,
   which exercises Envoy's route timeout (disabled) and stream idle timeout
   (15 min, kept alive by headscale's map keep-alives).

## Files

| File | Role |
|---|---|
| `kustomization.yaml` | Namespaces, stock headscale, HTTPRoute, plus the shipped `deploy/components/gateway` and `gateway-issuer-dev` |
| `namespace.yaml` | `tenant-spike`, labelled like an operator tenant namespace; `spike-client` for the device |
| `headscale.yaml` | headscale 0.29.7 (released image, digest-pinned), sqlite, `server_url https://spike.know-me.tools` |
| `httproute.yaml` | Same shape as the operator's route (`internal/workload/httproute.go`) |
| `client.yaml` | `tailscale/tailscale:v1.104.6` in userspace mode; `hostAliases` → Envoy Service ClusterIP; `SSL_CERT_FILE` → dev CA |
| `run.sh` | The procedure; writes evidence and a `verdict` file |
| `envoypatchpolicy-fallback.yaml` | Documented fallback, never applied by `run.sh` |

## Prerequisites

The k3d cluster from the boundary harness, with Traefik disabled
(`--k3s-arg "--disable=traefik@server:*"`) so nothing else answers on the
nodes' `:80`/`:443`, and:

```sh
helm install cert-manager cert-manager --repo https://charts.jetstack.io \
  --version v1.21.3 -n cert-manager --create-namespace --set crds.enabled=true --wait
helm install eg oci://docker.io/envoyproxy/gateway-helm \
  --version v1.9.3 -n envoy-gateway-system --create-namespace --wait
```

Images: `ghcr.io/juanfont/headscale:0.29.7@sha256:11f8…b970`,
`docker.io/tailscale/tailscale:v1.104.6`, `docker.io/curlimages/curl:8.11.1`,
plus Envoy Gateway's own images. Host tools: `kubectl`, `jq`, `curl`.

## Run

```sh
KUBECTL="kubectl --context k3d-mtcp-e2e" \
  controlplane/hack/spike-ts2021/run.sh evidence/<date>/spike-ts2021
```

The evidence directory receives the run log, the applied policies and their
status, the Envoy route config dump, `nodes.json`, the tailscale, headscale
and Envoy logs, the host probes, the pulled image references and `verdict`
(`PASS`, `FAIL` or `PRECONDITION`). The pre-auth key goes only into a
Secret; it is never written to evidence.

Clean up with `kubectl delete -k controlplane/hack/spike-ts2021` and
`kubectl delete ns spike-client`. This also removes the shared Gateway
objects, so run it before applying `deploy/overlays/dev`, or re-apply the
overlay afterwards.

## Pass, fail and the stop rule

PASS needs all of: both policies `Accepted`, the HTTPRoute `Accepted`,
`tailscale-control-protocol` and `websocket` in the route's
`upgrade_configs`, and the client `online` in headscale.

On FAIL, the change is **BLOCKED**:

1. Keep the evidence directory as it is.
2. Report BLOCKED to the operator with the evidence: which check failed, the
   Envoy access log for `/ts2021`, and the client's `noise dial` lines.
3. Do not deploy ingress-nginx or any other ingress controller (decision 4a
   is the fallback only with operator approval). Do not change `deploy/`
   without that approval.
4. With the operator's go-ahead, the next candidate is still Envoy Gateway:
   `envoypatchpolicy-fallback.yaml`, which needs EnvoyPatchPolicy enabled in
   Envoy Gateway. Its outcome also goes back to the operator before it lands
   in `deploy/components/gateway`.

## Known gaps to watch in the run

- The released 0.29.7 config may warn about keys that later versions
  renamed, and logs that the DERP map is empty. Neither affects `/ts2021`.
- If the client reports `online` but Envoy's access log has no `101` for
  `/ts2021`, check whether access logging is enabled before you conclude
  anything. The verdict uses headscale's view.
- The `:80` probe must print `refused` or `000`. Any HTTP status means
  something on the node answers on `:80`. The spike still passes, but
  record it: the client's port-80 attempt then depends on that responder.
