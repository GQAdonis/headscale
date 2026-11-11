package verify

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
)

func tenantWithReady(name string, status metav1.ConditionStatus) *tenancyv1alpha1.Tenant {
	t := &tenancyv1alpha1.Tenant{ObjectMeta: metav1.ObjectMeta{Name: name}}
	if status != "" {
		t.Status.Conditions = []metav1.Condition{{
			Type:               tenancyv1alpha1.ConditionReady,
			Status:             status,
			Reason:             "Test",
			LastTransitionTime: metav1.Now(),
		}}
	}

	return t
}

// Only Ready tenants are asked, at their in-cluster headscale Service.
func TestKubeTenantListerReadyOnly(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, tenancyv1alpha1.AddToScheme(scheme))

	reader := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		tenantWithReady("bravo", metav1.ConditionTrue),
		tenantWithReady("alpha", metav1.ConditionTrue),
		tenantWithReady("charlie", metav1.ConditionFalse),
		tenantWithReady("delta", ""),
		tenantWithReady("derp", metav1.ConditionTrue), // reserved: never a target
	).Build()

	targets, err := KubeTenantLister{Reader: reader}.ReadyTenants(context.Background())
	require.NoError(t, err)
	require.Equal(t, []Target{
		{Tenant: "alpha", URL: "http://headscale.tenant-alpha.svc:8080/verify"},
		{Tenant: "bravo", URL: "http://headscale.tenant-bravo.svc:8080/verify"},
	}, targets)
}
