# AGENTS.md

Headscale is an open-source Tailscale control server in Go. This file holds
what the code cannot tell you. Directories with their own rules carry a nested
`AGENTS.md`: `hscontrol/db/` (migrations), `integration/`, `tools/bump/`
(version pins), `.github/` (Actions lock).

## Commands

```bash
nix develop                  # pinned toolchain (Go, golangci-lint, prek)
make dev                     # fmt + lint + test + build
make test                    # CGO_ENABLED=1 go test -race ./...
make fmt                     # format Go, docs, Nix and config files
make lint                    # golangci-lint
make generate                # go generate ./... + API clients in gen/
go test ./hscontrol/state -run 'TestName$'
nix build -L .#checks.x86_64-linux.gorace   # CI race check

go run ./cmd/hi doctor       # integration tests: read cmd/hi/README.md first
go run ./cmd/hi run "TestName"
```

The dev shell exports `CGO_ENABLED=0`; `-race` needs cgo.

Read `cmd/hi/README.md` in full before any `hi` command. Never guess flags.

## Pre-commit

`prek install` once in the dev shell; hooks match CI (treefmt, mdformat,
zizmor, `golangci-lint --new-from-rev=HEAD~1`, vendor hash). Never skip them
(`--no-verify`, `SKIP=`).

## Rules that are not visible in the code

- **Tags XOR user ownership.** A node is tagged or user-owned, never both.
  `node.IsTagged()` (`hscontrol/types/node.go`) is authoritative: a tagged node
  may still have `UserID` set for "created by" tracking.

  ```go
  if node.UserID().Valid() { /* assume user-owned */ }       // WRONG
  if node.UserID().Valid() && !node.IsTagged() { /* ok */ }  // correct
  ```

  Tagged nodes appear to clients as the `TaggedDevices` user
  (`hscontrol/types/users.go`). Ownership checks live in
  `validateNodeOwnership()` (`hscontrol/state/tags.go`).

- **Cross-subsystem work goes through `State`** (`hscontrol/state/state.go`),
  not the database directly. `NodeStore` writes rebuild a full snapshot;
  measure before changing hot-path code.

- **`hscontrol/policy/v2` is the only policy implementation.**
  `hscontrol/policy/policy.go` is thin wrappers.

- **`types`, `derp`, `dns` and `policy` never import `hscontrol/config`.**

- **Read paths use views.** Response serializers read through
  `NodeView`/`UserView`/`PreAuthKeyView`/`CredentialView`. `AsStruct()` clones
  the record; use it only for DB writes and mutable working copies.
  `grep AsStruct hscontrol/api` must come back empty.

- **zerolog**: prefer single-line chains. When building an event
  incrementally, reassign it (`e = e.Str("k", v)`); otherwise the field is
  silently dropped.

## Generated files — do not edit

- `gen/`: `make client` from the OpenAPI spec.
- `hscontrol/types/config_docs_generated.go`, `nix/options.generated.nix`,
  `docs/ref/configuration-options.md`, `docs/ref/config-example.yaml`:
  `go generate ./hscontrol/types/`.
- `services.headscale.settings` options come only from
  `nix/options.generated.nix`. Never declare one in `nix/module.nix`; the
  module only sets values, below `lib.mkDefault`.

## Dependencies

- Any `go.mod`/`go.sum` change needs `go run ./cmd/vendorhash update`, or
  `nix build` breaks.
- `go.mod`'s `go` directive must not exceed the Go nixpkgs ships; nix builds
  use `GOTOOLCHAIN=local`. `go get` raises it silently.
- Full rules: `tools/bump/AGENTS.md`.

## Testing

- Prefer `hscontrol/servertest/` (in-memory) over `integration/` (Docker).
- Integration flakes are almost always code. Read `hs-*.stderr.log` before
  blaming Docker.
- Some races surface only on SQLite or only on PostgreSQL (`hi run --postgres`).

## Public contract

The NixOS test kit is consumed by other projects: the "Contract" in
`nix/README.md` (`nix/testkit.nix`, `nix/testkit-peer.nix`, the embedded DERP
region, `HEADSCALE_DEBUG_INSECURE_TLS_LISTEN_ADDR`, the CLI commands
`hs-authkey` calls). Breaking it needs a "NixOS test kit" BREAKING entry in
`CHANGELOG.md`.

## Commits

Go style: `package: imperative description`, e.g.
`state: fix policy change race in UpdateNodeFromMapRequest`. Not Conventional
Commits.

## This fork

`GQAdonis/headscale` adds, beside upstream's unchanged core:

- `controlplane/`: a nested Go module (operator and `headscale-mcp`). The root `go build ./...` and `go test ./...`
  skip it; run its checks from `controlplane/` (see `controlplane/README.md`). It may import only `gen/client/v1`
  from the core module (`controlplane/hack/check-imports.sh`). After an upstream sync, rebuild it first: upstream
  regenerates `gen/client/v1`.
- `deploy/`: Kustomize manifests. A push to `main` touching `controlplane/`, `deploy/`, `gen/client/v1/` or
  `.github/workflows/deploy-ssr.yml` deploys to production and restarts tenants.
- `agent-skills/`: Agent Skills and plugins. Edit shared scripts in `agent-skills/lib/`, then run
  `agent-skills/hack/sync.sh` and `agent-skills/hack/validate.py`.
- Docs for all of it: `docs/multi-tenancy/`, `docs/ref/integration/agent-skills.md`. They are published to
  <https://gqadonis.github.io/headscale/> by `.github/workflows/docs-pages.yml` from `mkdocs.fork.yml`, which inherits
  `mkdocs.yml`. Change the fork's URLs and plugins in `mkdocs.fork.yml`, never in `mkdocs.yml`.

Pull requests go to `GQAdonis/headscale`, never upstream. Track upstream by merging its `main`, not rebasing: the
fork's history is published.

<!-- prometheus-team-routing:start v1 -->

For every code task, read `.agent-team/project-routing.json`, then its active team manifest and the relevant role instructions. Default to that team, selecting only roles whose responsibilities and ownership match the work. Preserve native permissions, models, concurrency limits and existing project instructions.
For UI work, load the role-bound `prometheus-ui-ux` or `prometheus-ui-review` skill. Prefer `.agents/UI_UX_PROTOCOL.md` when present; otherwise use the installed `prometheus-ui-ux/references/UI_UX_PROTOCOL.md`. Backend work must not load UI guidance.
Use native delegation when available. If unavailable, follow the selected role instructions sequentially and report that limitation. Review in the builder context is not independent review. Keep reviewers dormant until the complete implementation phase; allow one batched correction/confirmation cycle. Respect user-only skill invocation restrictions. Zed external ACP agents use their own native configuration; parallel UI threads are not an automatic delegation API.
Cross-team requests: when work needs another team, run `team-discover` (capabilities, paths) and `team-request`; a same-repo team gets an intake task, any other team gets a `team:<id>` GitHub issue. If this team has a card, run `team-intake` to import open `team:<id>` issues as tasks for its intake role, and triage them before other work.
<!-- prometheus-team-routing:end -->
