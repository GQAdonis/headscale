package workload

import (
	"testing"

	"github.com/stretchr/testify/require"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
)

// Spec "Per-tenant route / Route created": one HTTPRoute in tenant-alpha
// for exactly alpha.know-me.tools, backed by alpha's Service on http,
// attached to the shared Gateway's HTTPS listener.
func TestHTTPRouteShape(t *testing.T) {
	gw := DefaultGatewayRef()
	route := HTTPRoute("alpha", "tenant-alpha", "alpha.know-me.tools", gw)

	require.Equal(t, RouteName, route.Name)
	require.Equal(t, "tenant-alpha", route.Namespace)
	require.Equal(t, "alpha", route.Labels[tenancyv1alpha1.LabelTenant])
	require.Equal(t, tenancyv1alpha1.ManagedByValue, route.Labels[tenancyv1alpha1.LabelManagedBy])
	require.Empty(t, route.OwnerReferences)

	require.Equal(t, []gatewayv1.Hostname{"alpha.know-me.tools"}, route.Spec.Hostnames, "exactly the tenant's hostname, no wildcard")

	require.Len(t, route.Spec.ParentRefs, 1)
	parent := route.Spec.ParentRefs[0]
	require.Equal(t, gatewayv1.GroupName, string(*parent.Group))
	require.Equal(t, "Gateway", string(*parent.Kind))
	require.Equal(t, "envoy-gateway-system", string(*parent.Namespace))
	require.Equal(t, "tenants", string(parent.Name))
	require.Equal(t, "https", string(*parent.SectionName))

	require.Len(t, route.Spec.Rules, 1)
	rule := route.Spec.Rules[0]
	require.Len(t, rule.Matches, 1)
	require.Equal(t, gatewayv1.PathMatchPathPrefix, *rule.Matches[0].Path.Type)
	require.Equal(t, "/", *rule.Matches[0].Path.Value, "/ts2021 and /api/v1 reach the same instance")
	require.Empty(t, rule.Filters)

	require.Len(t, rule.BackendRefs, 1)
	backend := rule.BackendRefs[0]
	require.Empty(t, string(*backend.Group), "core group: a Service")
	require.Equal(t, "Service", string(*backend.Kind))
	require.Equal(t, ServiceName, string(backend.Name))
	require.Nil(t, backend.Namespace, "same namespace: no ReferenceGrant")
	require.Equal(t, int32(8080), *backend.Port)
	require.Equal(t, int32(1), *backend.Weight)
}

func TestGatewayRefValidate(t *testing.T) {
	require.NoError(t, DefaultGatewayRef().Validate())

	for _, bad := range []GatewayRef{
		{},
		{Namespace: "Envoy", Name: "tenants", Listener: "https"},
		{Namespace: "envoy-gateway-system", Name: "", Listener: "https"},
		{Namespace: "envoy-gateway-system", Name: "tenants", Listener: ""},
		{Namespace: "envoy-gateway-system", Name: "tenants", Listener: "HTTPS"},
	} {
		require.ErrorIs(t, bad.Validate(), ErrRouteConfig, "%+v", bad)
	}
}
