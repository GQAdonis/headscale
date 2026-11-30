// Package testenv shares envtest setup between controller test suites.
//
// envtest needs kube-apiserver and etcd binaries; `make test` installs them
// with setup-envtest and exports KUBEBUILDER_ASSETS. Without the assets the
// envtest suites skip, unless CONTROLPLANE_REQUIRE_ENVTEST=1 (set by the
// Makefile and CI), in which case they fail so CI can never pass by
// silently skipping.
package testenv

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
)

// RequireEnv makes missing envtest assets a failure instead of a skip.
const RequireEnv = "CONTROLPLANE_REQUIRE_ENVTEST"

// RepoRoot returns the repository root (the parent of controlplane/).
func RepoRoot() string {
	_, file, _, _ := runtime.Caller(0)

	return filepath.Join(filepath.Dir(file), "..", "..", "..")
}

// CRDDirectory is where controller-gen writes the CRDs (deploy/base/crd).
// Tests install exactly the manifests that ship.
func CRDDirectory() string {
	return filepath.Join(RepoRoot(), "deploy", "base", "crd")
}

// SkipIfUnavailable skips (or fails, under RequireEnv) when envtest
// binaries are not configured.
func SkipIfUnavailable(t *testing.T) {
	t.Helper()

	if os.Getenv("KUBEBUILDER_ASSETS") != "" {
		return
	}

	if os.Getenv(RequireEnv) == "1" {
		t.Fatalf("KUBEBUILDER_ASSETS is not set but %s=1; run `make test`", RequireEnv)
	}

	t.Skip("KUBEBUILDER_ASSETS not set; run `make test` to install envtest binaries")
}

// GatewayAPICRDDirectory is the standard-channel Gateway API CRDs of the
// sigs.k8s.io/gateway-api version in go.mod, read from the module cache
// (the module ships config/crd). The cluster installs the same channel
// through the Envoy Gateway Helm chart.
func GatewayAPICRDDirectory(ctx context.Context) (string, error) {
	cmd := exec.CommandContext(ctx, "go", "list", "-m", "-f", "{{.Dir}}", "sigs.k8s.io/gateway-api")
	cmd.Dir = filepath.Join(RepoRoot(), "controlplane")

	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("locate sigs.k8s.io/gateway-api module: %w", err)
	}

	dir := strings.TrimSpace(string(out))
	if dir == "" {
		return "", errors.New("locate sigs.k8s.io/gateway-api module: not in the module cache (run go mod download)")
	}

	return filepath.Join(dir, "config", "crd", "standard"), nil
}

// New returns an envtest environment that installs the shipped CRDs and
// the Gateway API CRDs.
func New() (*envtest.Environment, error) {
	gatewayCRDs, err := GatewayAPICRDDirectory(context.Background())
	if err != nil {
		return nil, err
	}

	return &envtest.Environment{
		CRDDirectoryPaths:     []string{CRDDirectory(), gatewayCRDs},
		ErrorIfCRDPathMissing: true,
	}, nil
}

// Scheme returns a scheme with client-go, tenancy and Gateway API (v1)
// types registered, like cmd/operator's.
func Scheme() (*k8sruntime.Scheme, error) {
	scheme := k8sruntime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		return nil, fmt.Errorf("register client-go types: %w", err)
	}

	if err := tenancyv1alpha1.AddToScheme(scheme); err != nil {
		return nil, fmt.Errorf("register tenancy types: %w", err)
	}

	if err := gatewayv1.Install(scheme); err != nil {
		return nil, fmt.Errorf("register gateway API types: %w", err)
	}

	return scheme, nil
}
