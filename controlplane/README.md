# controlplane

The multi-tenant control plane: a Kubernetes operator that provisions,
routes and manages one headscale instance per `Tenant`. It is a nested Go
module (`github.com/juanfont/headscale/controlplane`) that talks to tenant
headscale instances only through the HTTP `/api/v1` client in
`gen/client/v1`; it never imports `hscontrol`.

Deployment manifests live in `../deploy` (see `../deploy/base/README.md`).

## Building

The operator is built **only by its Dockerfile**:

```sh
# from the repository root (go.mod replaces the core module with ../)
docker build -f controlplane/Dockerfile -t headscale-controlplane:dev .
```

The root `flake.nix` has no package for the operator, and the root
`flakehashes.json` vendor hash does not cover `controlplane/go.mod`;
`nix build` builds headscale only. This is a recorded operator decision
(D-04, 2026-11-14), not an omission: keep it this way unless that decision
is revisited, in which case a nix package and its own vendor hash must be
added together.

For local work, `make build` writes `bin/operator` with the Go toolchain
pinned in `go.mod`.

## Checks

Run from this directory. The root `go build ./...` and `go test ./...`
never descend into this module, so these targets are the only checks that
cover it:

| Target | What it runs |
| --- | --- |
| `make verify-generated` | regenerates DeepCopy, CRD and RBAC output and fails on any diff or untracked generated file |
| `make vet build test` | `go vet`, the operator build, unit and envtest tests |
| `make test-postgres` | provisioner integration tests against a real Postgres (Docker required) |
| `make test-race` | the test suite under the race detector |
| `make lint` | `golangci-lint` (v2) |
| `make deploy-render` | `kustomize build` of every `deploy/` entry point plus policy checks |
| `make monitoring-render` | `hack/check_monitoring_render.sh`: the ServiceMonitor relabel check and its negative control |

CI runs the same checks in `.github/workflows/controlplane.yml`, path
filtered to `controlplane/**` and `deploy/**`. That workflow is kept out of
upstream headscale pull requests.
