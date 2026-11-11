package controller

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"sigs.k8s.io/yaml"

	"github.com/juanfont/headscale/controlplane/internal/testenv"
)

// TestDefaultDenyTemplateMatchesReconciler keeps the reference template in
// deploy/base/tenant-templates paired with the policy the reconciler
// renders, so reviewers reading deploy/ see what tenants actually get.
func TestDefaultDenyTemplateMatchesReconciler(t *testing.T) {
	path := filepath.Join(testenv.RepoRoot(), "deploy", "base", "tenant-templates", "default-deny-networkpolicy.yaml")

	raw, err := os.ReadFile(path)
	require.NoError(t, err)

	template := &networkingv1.NetworkPolicy{}
	require.NoError(t, yaml.UnmarshalStrict(raw, template))

	rendered := DefaultDenyNetworkPolicy("tenant-alpha", "alpha")

	require.Equal(t, rendered.Name, template.Name)
	require.True(t, equality.Semantic.DeepEqual(rendered.Spec, template.Spec),
		"template spec %+v differs from rendered spec %+v", template.Spec, rendered.Spec)
}
