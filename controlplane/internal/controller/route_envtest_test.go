package controller

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/workload"
)

// On a real API server with the Gateway API CRDs (validation and defaulting
// included), the tenant route is created, accepted by the fake Gateway
// controller, and restored through the HTTPRoute watch when edited.
func TestEnvRouteCreatedAndDriftRestored(t *testing.T) {
	s := requireEnvSuite(t)
	ctx := context.Background()

	const name, ns = "env-route", "tenant-env-route"

	createTenant(t, s.client, name)
	waitReady(t, s.client, name)

	key := types.NamespacedName{Namespace: ns, Name: workload.RouteName}
	route := &gatewayv1.HTTPRoute{}
	require.NoError(t, s.client.Get(ctx, key, route))

	desired := workload.HTTPRoute(name, ns, "env-route.know-me.tools", workload.DefaultGatewayRef())
	require.True(t, routeSpecInSync(&route.Spec, &desired.Spec),
		"the API server's defaulting must not make the desired spec look drifted: %+v", route.Spec)
	require.Equal(t, name, route.Labels[tenancyv1alpha1.LabelTenant])

	// Point the route at another tenant's hostname: the watch restores it.
	route.Spec.Hostnames = []gatewayv1.Hostname{"someone-else.know-me.tools"}
	require.NoError(t, s.client.Update(ctx, route))

	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		got := &gatewayv1.HTTPRoute{}
		assert.NoError(ct, s.client.Get(ctx, key, got))
		assert.Equal(ct, []gatewayv1.Hostname{"env-route.know-me.tools"}, got.Spec.Hostnames)
	}, envTimeout, envTick)

	waitReady(t, s.client, name)
}
