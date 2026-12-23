package controller

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"

	"github.com/juanfont/headscale/controlplane/internal/testenv"
	"github.com/juanfont/headscale/controlplane/internal/workload"
)

// These tests read the RBAC that `make manifests` generates from the
// kubebuilder markers, i.e. exactly what deploy/base installs (security
// review 6.4, B1 and M7).

type generatedRoles struct {
	clusterRoles map[string]rbacv1.ClusterRole
	roles        map[string]rbacv1.Role
}

func loadGeneratedRoles(t *testing.T, files ...string) generatedRoles {
	t.Helper()

	out := generatedRoles{clusterRoles: map[string]rbacv1.ClusterRole{}, roles: map[string]rbacv1.Role{}}

	for _, file := range files {
		f, err := os.Open(filepath.Join(testenv.RepoRoot(), "deploy", "base", "rbac", file))
		require.NoError(t, err)

		t.Cleanup(func() { _ = f.Close() })

		dec := utilyaml.NewYAMLOrJSONDecoder(f, 4096)

		for {
			var doc struct {
				Kind     string              `json:"kind"`
				Metadata metav1.ObjectMeta   `json:"metadata"`
				Rules    []rbacv1.PolicyRule `json:"rules"`
			}

			err := dec.Decode(&doc)
			if errors.Is(err, io.EOF) {
				break
			}

			require.NoError(t, err)

			switch doc.Kind {
			case "ClusterRole":
				out.clusterRoles[doc.Metadata.Name] = rbacv1.ClusterRole{ObjectMeta: doc.Metadata, Rules: doc.Rules}
			case "Role":
				out.roles[doc.Metadata.Name] = rbacv1.Role{ObjectMeta: doc.Metadata, Rules: doc.Rules}
			}
		}
	}

	return out
}

var readOnlyVerbs = []string{"get", "list", "watch"}

// workloadResources are namespaced objects the operator writes in tenant
// namespaces and watches cluster-wide; its cluster-wide role may only read
// them.
var workloadResources = map[schema.GroupResource]bool{
	{Group: "apps", Resource: "deployments"}:                     true,
	{Group: "networking.k8s.io", Resource: "networkpolicies"}:    true,
	{Group: "gateway.networking.k8s.io", Resource: "httproutes"}: true,
}

// coreWorkloadResources are core-group resources the cluster-wide role must
// not mention at all.
var coreWorkloadResources = map[string]bool{
	"secrets": true, "configmaps": true, "services": true,
	"persistentvolumeclaims": true, "pods": true, "pods/exec": true,
}

// Review 6.4 B1: the cluster-wide ClusterRole carries no Secret, ConfigMap,
// Service, PVC or pod access and only reads Deployments, NetworkPolicies
// and HTTPRoutes; RoleBinding writes and bind are pinned by name.
func TestOperatorClusterRoleHasNoNamespacedWrites(t *testing.T) {
	roles := loadGeneratedRoles(t, "role.yaml")

	cr, ok := roles.clusterRoles["controlplane-operator"]
	require.True(t, ok, "ClusterRole controlplane-operator not generated")

	for _, rule := range cr.Rules {
		for _, group := range rule.APIGroups {
			for _, resource := range rule.Resources {
				gr := schema.GroupResource{Group: group, Resource: resource}

				switch {
				case coreWorkloadResources[gr.Resource] && gr.Group == "":
					t.Errorf("ClusterRole grants %v on %s; only the tenant workload role may", rule.Verbs, gr)
				case workloadResources[gr]:
					for _, verb := range rule.Verbs {
						require.Contains(t, readOnlyVerbs, verb, "ClusterRole may only read %s", gr)
					}
				case gr == schema.GroupResource{Group: rbacv1.GroupName, Resource: "rolebindings"}:
					if !slices.Equal(rule.Verbs, []string{"create"}) {
						require.Equal(t, []string{OperatorRoleBindingName}, rule.ResourceNames,
							"RoleBinding %v must be limited to %s", rule.Verbs, OperatorRoleBindingName)
					}
				case gr == schema.GroupResource{Group: rbacv1.GroupName, Resource: "clusterroles"}:
					require.Equal(t, []string{"bind"}, rule.Verbs)
					require.Equal(t, []string{TenantWorkloadClusterRole}, rule.ResourceNames)
				case gr.Resource == "namespaces":
					// delete is needed for the tenant purge and is fenced by
					// admission policy tenant-namespace-identity (SEC-9,
					// TestNamespaceDeletePolicy); update stays out.
					require.NotContains(t, rule.Verbs, "update")
				}
			}
		}
	}
}

// Review 6.4 B1: the tenant workload ClusterRole carries the namespaced
// writes, limited by name wherever RBAC allows.
func TestTenantWorkloadRoleIsNameScoped(t *testing.T) {
	roles := loadGeneratedRoles(t, filepath.Join("tenant-workload", "role.yaml"))

	cr, ok := roles.clusterRoles[TenantWorkloadClusterRole]
	require.True(t, ok, "ClusterRole %s not generated", TenantWorkloadClusterRole)

	named := map[string][]string{
		"secrets":                {AdminKeySecretName, DatabaseSecretName, PreAuthKeySecretName, workload.SignInActiveSecretName},
		"configmaps":             {"headscale-config"},
		"services":               {"headscale"},
		"persistentvolumeclaims": {"headscale-data"},
	}

	readsSignIn := false

	for _, rule := range cr.Rules {
		// The sign-in secret is the administrator's: read-only.
		if slices.Equal(rule.ResourceNames, []string{workload.SignInSecretName}) {
			require.Equal(t, []string{"secrets"}, rule.Resources)
			require.Equal(t, []string{"get"}, rule.Verbs)

			readsSignIn = true

			continue
		}

		for _, resource := range rule.Resources {
			want, isNamed := named[resource]
			if !isNamed || slices.Equal(rule.Verbs, []string{"create"}) {
				continue
			}

			got := slices.Clone(rule.ResourceNames)
			slices.Sort(got)
			slices.Sort(want)
			require.Equal(t, want, got, "%s %v must be limited by name", resource, rule.Verbs)
		}

		if slices.Contains(rule.Resources, "pods/exec") {
			require.Equal(t, []string{"create"}, rule.Verbs)
		}
	}

	require.True(t, readsSignIn, "no rule reads Secret %s", workload.SignInSecretName)
}

// Review 6.4 M7: in its own namespace the operator reads only the Postgres
// admin Secret and reads/updates only the address ledger.
func TestOperatorRoleSecretsNamed(t *testing.T) {
	roles := loadGeneratedRoles(t, "role.yaml")

	role, ok := roles.roles["controlplane-operator"]
	require.True(t, ok, "Role controlplane-operator not generated")
	require.Equal(t, DefaultOperatorNamespace, role.Namespace)

	for _, rule := range role.Rules {
		switch {
		case slices.Contains(rule.Resources, "secrets"):
			require.Equal(t, []string{"get"}, rule.Verbs)
			require.Equal(t, []string{"postgres-admin"}, rule.ResourceNames)
		case slices.Contains(rule.Resources, "configmaps") && !slices.Equal(rule.Verbs, []string{"create"}):
			require.Equal(t, []string{"tenant-address-ledger"}, rule.ResourceNames)
			require.NotContains(t, rule.Verbs, "list")
			require.NotContains(t, rule.Verbs, "watch")
		}
	}
}
