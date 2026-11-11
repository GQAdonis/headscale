// Package testenv shares envtest setup between controller test suites.
//
// envtest needs kube-apiserver and etcd binaries; `make test` installs them
// with setup-envtest and exports KUBEBUILDER_ASSETS. Without the assets the
// envtest suites skip, unless CONTROLPLANE_REQUIRE_ENVTEST=1 (set by the
// Makefile and CI), in which case they fail so CI can never pass by
// silently skipping.
package testenv

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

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

// New returns an envtest environment that installs the shipped CRDs.
func New() *envtest.Environment {
	return &envtest.Environment{
		CRDDirectoryPaths:     []string{CRDDirectory()},
		ErrorIfCRDPathMissing: true,
	}
}

// Scheme returns a scheme with client-go and tenancy types registered.
func Scheme() (*k8sruntime.Scheme, error) {
	scheme := k8sruntime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		return nil, fmt.Errorf("register client-go types: %w", err)
	}

	if err := tenancyv1alpha1.AddToScheme(scheme); err != nil {
		return nil, fmt.Errorf("register tenancy types: %w", err)
	}

	return scheme, nil
}
