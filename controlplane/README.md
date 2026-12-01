# controlplane

The multi-tenant control plane: a Kubernetes operator that provisions,
routes and manages one headscale instance per `Tenant`, and `headscale-mcp`,
an MCP server that gives AI agents typed tools for headscale and for
`Tenant` objects. It is a nested Go module
(`github.com/juanfont/headscale/controlplane`) that talks to headscale only
over HTTP: the `/api/v1` client in `gen/client/v1`, plus plain requests for
the few `/api/v2` calls `headscale-mcp` makes. It never imports `hscontrol`,
and `hack/check-imports.sh` enforces that `gen/client/v1` is the only
package it takes from the core module.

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

For local work, `make build` writes `bin/operator` and `bin/headscale-mcp`
with the Go toolchain pinned in `go.mod`.

## headscale-mcp

`cmd/headscale-mcp` (tools in `internal/mcpserver`) is a stdio MCP server.
Any headscale tool can target a tenant by name (resolved through the
kubeconfig) or a server given by `--headscale-url` and `--api-key-file`.
Mutating tools need `confirm` for destructive actions, minted keys go only
to mode-0600 files, `--read-only` drops every mutating tool, and the most
powerful writes need `--allow-privileged-writes`. Flags and installation are
in `../agent-skills/README.md`; the skills that use it are in
`../agent-skills/`.

```sh
go build -o headscale-mcp ./cmd/headscale-mcp
./headscale-mcp --read-only --context <kube-context>
```

Releases are built by `.github/workflows/agent-skills.yml` on an `mcp-v*`
tag.

## Checks

Run from this directory. The root `go build ./...` and `go test ./...`
never descend into this module, so these targets are the only checks that
cover it:

| Target                   | What it runs                                                                                 |
| ------------------------ | -------------------------------------------------------------------------------------------- |
| `make verify-generated`  | regenerates DeepCopy, CRD and RBAC output and fails on any diff or untracked generated file  |
| `make vet build test`    | `go vet`, the operator build, unit and envtest tests                                         |
| `make test-postgres`     | provisioner integration tests against a real Postgres (Docker required)                      |
| `make test-race`         | the test suite under the race detector                                                       |
| `make lint`              | `golangci-lint` (v2)                                                                         |
| `make deploy-render`     | `kustomize build` of every `deploy/` entry point plus policy checks                          |
| `make monitoring-render` | `hack/check_monitoring_render.sh`: the ServiceMonitor relabel check and its negative control |

CI runs the same checks in `.github/workflows/controlplane.yml`, path
filtered to `controlplane/**`, `deploy/**` and `gen/client/v1/**`. That
workflow is kept out of upstream headscale pull requests. A push to `main`
under the same paths also runs `.github/workflows/deploy-ssr.yml`, which
deploys to production; see `docs/multi-tenancy/install.md`.

After an upstream sync, rebuild and run the checks here first: upstream
regenerates `gen/client/v1`, and the operator and `headscale-mcp` compile
against it.
