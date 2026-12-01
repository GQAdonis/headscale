# Control plane module tasks. Run from controlplane/.
#
# Root `go build ./...` / `go test ./...` never descend into this nested
# module; these targets (and .github/workflows/controlplane.yml) are the only checks that
# cover it.

SHELL := /usr/bin/env bash
.SHELLFLAGS := -o pipefail -ec

DEPLOY_DIR := ../deploy
BIN_DIR    := $(CURDIR)/bin

# envtest binaries track the k8s.io/api minor version in go.mod (v0.37.x -> 1.37.x).
ENVTEST_K8S_VERSION ?= $(shell go list -m -f '{{.Version}}' k8s.io/api | awk -F'[v.]' '{printf "1.%d.x", $$3}')
ENVTEST_ASSETS = $(shell go tool setup-envtest use $(ENVTEST_K8S_VERSION) --bin-dir $(BIN_DIR) -p path)

CONTROLLER_GEN := go tool controller-gen

.PHONY: all
all: generate manifests fmt vet build test

##@ Generation (controller-gen output is committed; never hand-edit it)

.PHONY: generate
generate: ## Generate DeepCopy methods for the API types.
	$(CONTROLLER_GEN) object paths=./api/...

.PHONY: manifests
manifests: ## Generate the Tenant CRD, the operator ClusterRole/Role and the per-tenant workload ClusterRole into deploy/base.
	$(CONTROLLER_GEN) crd paths=./api/... output:crd:artifacts:config=$(DEPLOY_DIR)/base/crd
	$(CONTROLLER_GEN) rbac:roleName=controlplane-operator paths=./internal/controller/... output:rbac:artifacts:config=$(DEPLOY_DIR)/base/rbac
	$(CONTROLLER_GEN) rbac:roleName=controlplane-tenant-workload paths=./internal/tenantrbac/... output:rbac:artifacts:config=$(DEPLOY_DIR)/base/rbac/tenant-workload

# Every path controller-gen writes to (generate and manifests above).
GENERATED_PATHS := ./api $(DEPLOY_DIR)/base/crd $(DEPLOY_DIR)/base/rbac

.PHONY: verify-generated
verify-generated: generate manifests ## Fail if generated files are stale or new generated files are untracked (W-05).
	git diff --exit-code -- . $(GENERATED_PATHS)
	@changed=$$(git status --porcelain --untracked-files=all -- $(GENERATED_PATHS)); \
	if [ -n "$$changed" ]; then \
		echo "verify-generated: generated output is not committed (untracked or modified):"; \
		echo "$$changed"; \
		exit 1; \
	fi

##@ Checks

.PHONY: fmt
fmt:
	go fmt ./...

.PHONY: vet
vet:
	go vet ./...

.PHONY: build
build:
	go build -o $(BIN_DIR)/operator ./cmd/operator
	go build -o $(BIN_DIR)/headscale-mcp ./cmd/headscale-mcp

.PHONY: test
test: ## Unit and envtest tests; envtest is required here, never skipped.
	KUBEBUILDER_ASSETS="$(ENVTEST_ASSETS)" CONTROLPLANE_REQUIRE_ENVTEST=1 go test -shuffle=on ./...

.PHONY: test-postgres
test-postgres: ## Postgres provisioner integration tests; Docker is required here, never skipped.
	CONTROLPLANE_REQUIRE_POSTGRES=1 go test -count=1 -run Integration ./internal/pgprovision/...

.PHONY: test-race
test-race:
	KUBEBUILDER_ASSETS="$(ENVTEST_ASSETS)" CONTROLPLANE_REQUIRE_ENVTEST=1 CGO_ENABLED=1 go test -race ./...

.PHONY: lint
lint: ## Requires golangci-lint v2 on PATH (nix develop provides it).
	golangci-lint run --timeout 5m

.PHONY: test-e2e-lib
test-e2e-lib: ## e2e harness shell library: redaction, evidence scan, restores (no cluster needed).
	bash hack/e2e/lib/redact_test.sh

.PHONY: import-guard
import-guard: ## Constraint controlplane-isolated-from-core: only gen/client/v1 may come from the core module.
	./hack/check-imports.sh

.PHONY: deploy-render
deploy-render: ## kustomize build every entry point under deploy/ and check for Secret data.
	./hack/check-deploy.sh $(DEPLOY_DIR)

.PHONY: monitoring-render
monitoring-render: ## DB-1: ServiceMonitor relabel check on overlays/dev-monitoring, plus its negative control.
	./hack/check_monitoring_render.sh

.PHONY: ci
ci: verify-generated vet build import-guard test test-postgres test-race lint deploy-render monitoring-render
