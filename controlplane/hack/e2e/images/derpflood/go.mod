// derpflood is its own module so the controlplane module's ./... (go build,
// go vet, go test, golangci-lint) never compiles it. Requirements are
// resolved inside the image build (images/derpflood.Dockerfile) at the
// tailscale.com version of the repository root go.mod.
module example.invalid/derpflood

go 1.27.3
