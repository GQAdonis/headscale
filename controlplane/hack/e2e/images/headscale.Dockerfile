# headscale image for the e2e harness, built from THIS tree (operator
# decision 2026-11-11: released 0.29.x images serve the gRPC-gateway REST
# API, not the HTTP /api/v1 that gen/client/v1 and the operator call).
#
# Same layout as the official release image (.goreleaser.yml `kos`, id
# ghcr): ./cmd/headscale built with CGO_ENABLED=0 onto
# gcr.io/distroless/base-debian13, binary at /ko-app/headscale and on PATH,
# so the operator's `command: [headscale]` and its `headscale apikeys
# create` exec resolve exactly as with the official image. ko is not
# required: this is a plain two-stage docker build.
#
# Build from the repository root (run.sh does this):
#   docker build -f controlplane/hack/e2e/images/headscale.Dockerfile \
#     -t <registry>/headscale-dev:e2e .
#
# E2E_BUILD_LABEL (lifecycle-acceptance LC-5): the harness builds this file
# twice from the same tree, with E2E_BUILD_LABEL=a (tag e2e, the operator
# default) and E2E_BUILD_LABEL=b (tag e2e-b, the upgrade target). The label
# is the only difference, so the binaries are identical and the image
# digests differ.
ARG GO_VERSION=1.27.4

FROM docker.io/library/golang:${GO_VERSION} AS build
ENV GOTOOLCHAIN=local CGO_ENABLED=0
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN go build -trimpath -ldflags="-s -w" \
      -o /out/headscale ./cmd/headscale

FROM gcr.io/distroless/base-debian13
ARG E2E_BUILD_LABEL=a
LABEL tools.know-me.e2e.build="${E2E_BUILD_LABEL}"
COPY --from=build /out/headscale /ko-app/headscale
ENV PATH=/ko-app:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
ENTRYPOINT ["/ko-app/headscale"]
