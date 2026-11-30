# derpflood for SEC-6 (security review 6.4 R14/H2): many concurrent DERP
# connections with fresh, unregistered node keys against the shared derper,
# so the operator's /verify bounds (global inflight, per-source rate limit)
# are exercised. Source: images/derpflood/ (its own Go module).
#
# Built like derpprobe.Dockerfile, at the tailscale.com version of the
# repository root go.mod (run.sh passes TAILSCALE_VERSION). Modules come
# through the Go module proxy and are verified against the checksum database.
ARG GO_VERSION=1.27.4

FROM docker.io/library/golang:${GO_VERSION} AS build
ENV GOTOOLCHAIN=local CGO_ENABLED=0
ARG TAILSCALE_VERSION=v1.105.0-pre.0.20261028221719-f7c1b8e52600
WORKDIR /src
COPY derpflood/go.mod derpflood/main.go ./
RUN go get "tailscale.com@${TAILSCALE_VERSION}" && \
	go mod tidy && \
	go list -m tailscale.com && \
	go build -trimpath -ldflags="-s -w" -o /derpflood .

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /derpflood /derpflood
USER 65532:65532
ENTRYPOINT ["/derpflood"]
