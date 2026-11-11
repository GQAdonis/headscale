# Operator image. Build from the repository root, because go.mod replaces
# github.com/juanfont/headscale with ../ (gen/client/v1 is used by later
# changes):
#
#   docker build -f controlplane/Dockerfile -t headscale-controlplane:dev .
ARG GO_VERSION=1.27.4
FROM golang:${GO_VERSION} AS build
WORKDIR /src
ENV GOTOOLCHAIN=local CGO_ENABLED=0
COPY go.mod go.sum ./
COPY controlplane/go.mod controlplane/go.sum ./controlplane/
RUN cd controlplane && go mod download
COPY gen/ ./gen/
COPY controlplane/ ./controlplane/
RUN cd controlplane && go build -trimpath -ldflags="-s -w" -o /out/operator ./cmd/operator

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/operator /operator
USER 65532:65532
ENTRYPOINT ["/operator"]
