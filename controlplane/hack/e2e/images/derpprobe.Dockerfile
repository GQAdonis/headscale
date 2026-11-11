# derpprobe for the SC-7 negative control "a node key registered in no
# tenant is refused": its probe clients connect with fresh node keys, so the
# shared derper must refuse them while /verify is reachable
# (deploy/components/derper/README.md, "SC-7 procedures").
#
# Built like controlplane/hack/derper/Dockerfile, at the same tailscale.com
# version (run.sh passes TAILSCALE_VERSION from the root go.mod).
ARG GO_VERSION=1.27.4

FROM docker.io/library/golang:${GO_VERSION} AS build
ENV GOTOOLCHAIN=local CGO_ENABLED=0
ARG TAILSCALE_VERSION=v1.105.0-pre.0.20261028221719-f7c1b8e52600
RUN go install -trimpath -ldflags="-s -w" "tailscale.com/cmd/derpprobe@${TAILSCALE_VERSION}"

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /go/bin/derpprobe /derpprobe
USER 65532:65532
ENTRYPOINT ["/derpprobe"]
