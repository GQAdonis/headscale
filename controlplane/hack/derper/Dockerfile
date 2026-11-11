# Shared derper image (OpenSpec change shared-derp-verify-fanout, task 5.2).
#
# Tailscale publishes no official derper image, and the repository's
# Dockerfile.derper is "for testing purposes only" (it clones an unpinned
# branch). This recipe builds tailscale.com/cmd/derper at exactly the
# tailscale.com version pinned in the repository root go.mod/go.sum, so the
# relay and the headscale core agree on the DERP protocol. The module is
# fetched through the Go module proxy and verified against the checksum
# database; tailscale.com's go.mod has no replace directives, so
# `go install <pkg>@<version>` is allowed.
#
# Build (the e2e harness, change tenant-isolation-acceptance, does this),
# from any directory, then pin the result by digest:
#
#   docker build -t localhost/derper-dev:e2e controlplane/hack/derper
#   k3d image import -c mtcp-e2e localhost/derper-dev:e2e
#   # digest: docker image inspect --format '{{index .RepoDigests 0}}' or the
#   # registry's manifest digest; deploy/components/derper documents where it goes.
#
# Keep TAILSCALE_VERSION equal to the tailscale.com line of the root go.mod
# (`go list -m tailscale.com` at the repository root) when tools/bump moves it.
ARG GO_VERSION=1.27.4

FROM golang:${GO_VERSION} AS build
ENV GOTOOLCHAIN=local CGO_ENABLED=0
ARG TAILSCALE_VERSION=v1.105.0-pre.0.20261028221719-f7c1b8e52600
RUN go install -trimpath -ldflags="-s -w" "tailscale.com/cmd/derper@${TAILSCALE_VERSION}"

# distroless static: no shell, CA certificates included, runs as 65532.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /go/bin/derper /derper
USER 65532:65532
ENTRYPOINT ["/derper"]
