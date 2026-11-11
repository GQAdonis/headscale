package controller

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/testenv"
	"github.com/juanfont/headscale/controlplane/internal/workload"
)

// envoyGatewayController is the controllerName Envoy Gateway reports in
// route status.
const envoyGatewayController = "gateway.envoyproxy.io/gatewayclass-controller"

// routeParentStatus is what a Gateway controller writes for one parent.
func routeParentStatus(ref gatewayv1.ParentReference, generation int64, accepted metav1.ConditionStatus, reason string) gatewayv1.RouteParentStatus {
	return gatewayv1.RouteParentStatus{
		ParentRef:      ref,
		ControllerName: envoyGatewayController,
		Conditions: []metav1.Condition{
			{
				Type: string(gatewayv1.RouteConditionAccepted), Status: accepted, Reason: reason,
				Message: "set by the fake gateway controller", ObservedGeneration: generation, LastTransitionTime: metav1.Now(),
			},
			{
				Type: string(gatewayv1.RouteConditionResolvedRefs), Status: metav1.ConditionTrue, Reason: string(gatewayv1.RouteReasonResolvedRefs),
				ObservedGeneration: generation, LastTransitionTime: metav1.Now(),
			},
		},
	}
}

// markRouteAccepted reports every parent of route as Accepted with
// resolved references, as Envoy Gateway does for a valid route.
func markRouteAccepted(route *gatewayv1.HTTPRoute) {
	route.Status.Parents = nil
	for _, ref := range route.Spec.ParentRefs {
		route.Status.Parents = append(route.Status.Parents,
			routeParentStatus(ref, route.Generation, metav1.ConditionTrue, string(gatewayv1.RouteReasonAccepted)))
	}
}

func routeAccepted(route *gatewayv1.HTTPRoute) bool {
	if len(route.Status.Parents) != len(route.Spec.ParentRefs) {
		return false
	}

	for _, p := range route.Status.Parents {
		if !meta.IsStatusConditionTrue(p.Conditions, string(gatewayv1.RouteConditionAccepted)) {
			return false
		}
	}

	return true
}

// gatewayInterceptor makes the fake client accept every created HTTPRoute,
// as a running Gateway controller would. (HTTPRoute is not registered as a
// status subresource on the fake, so the status set here is stored.)
func gatewayInterceptor() interceptor.Funcs {
	return interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if route, ok := obj.(*gatewayv1.HTTPRoute); ok {
				markRouteAccepted(route)
			}

			return c.Create(ctx, obj, opts...)
		},
	}
}

// runFakeGatewayController is the envtest counterpart: it accepts every
// operator-managed HTTPRoute that has no status yet, through the status
// subresource as Envoy Gateway does.
func runFakeGatewayController(ctx context.Context, c client.Client) {
	ticker := time.NewTicker(envTick)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		list := &gatewayv1.HTTPRouteList{}
		if err := c.List(ctx, list, client.MatchingLabels{tenancyv1alpha1.LabelManagedBy: tenancyv1alpha1.ManagedByValue}); err != nil {
			continue
		}

		for i := range list.Items {
			route := &list.Items[i]
			if routeAccepted(route) {
				continue
			}

			markRouteAccepted(route)

			if err := c.Status().Update(ctx, route); err != nil {
				fmt.Println("fake gateway controller:", err) //nolint:forbidigo // test diagnostics.
			}
		}
	}
}

// newFakeClientWith builds a fake client with the admin Secret, objs and
// the given interceptors (no kubelet or gateway behaviour unless passed).
func newFakeClientWith(t *testing.T, funcs interceptor.Funcs, objs ...client.Object) client.Client {
	t.Helper()

	scheme, err := testenv.Scheme()
	require.NoError(t, err)

	return fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&tenancyv1alpha1.Tenant{}).
		WithObjects(append([]client.Object{adminSecretFixture()}, objs...)...).
		WithInterceptorFuncs(funcs).
		Build()
}

func getRoute(t *testing.T, c client.Client) *gatewayv1.HTTPRoute {
	t.Helper()

	route := &gatewayv1.HTTPRoute{}
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Namespace: alphaNS, Name: workload.RouteName}, route))

	return route
}

// Spec "Per-tenant route / Route created".
func TestRouteCreated(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	r := newReconciler(t, c)

	res, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)
	require.Zero(t, res.RequeueAfter)

	tenant := getTenant(t, c, "alpha")
	requireCondition(t, tenant, tenancyv1alpha1.ConditionRouteReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)

	route := getRoute(t, c)
	require.Equal(t, []gatewayv1.Hostname{"alpha.know-me.tools"}, route.Spec.Hostnames)
	require.Equal(t, "alpha", route.Labels[tenancyv1alpha1.LabelTenant])
	require.Empty(t, route.OwnerReferences)

	require.Len(t, route.Spec.ParentRefs, 1)
	require.Equal(t, "tenants", string(route.Spec.ParentRefs[0].Name))
	require.Equal(t, "envoy-gateway-system", string(*route.Spec.ParentRefs[0].Namespace))
	require.Equal(t, "https", string(*route.Spec.ParentRefs[0].SectionName))

	backend := route.Spec.Rules[0].BackendRefs[0]
	require.Equal(t, workload.ServiceName, string(backend.Name))
	require.Equal(t, int32(8080), *backend.Port)

	// Exactly one route in the tenant namespace.
	routes := &gatewayv1.HTTPRouteList{}
	require.NoError(t, c.List(context.Background(), routes, client.InNamespace(alphaNS)))
	require.Len(t, routes.Items, 1)
}

// Two tenants get two routes, each with only its own hostname (spec "Host
// isolation" at the configuration level; the boundary run checks traffic).
func TestRoutesAreHostIsolated(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"), newTenant("bravo"))
	r := newReconciler(t, c)

	for _, name := range []string{"alpha", "bravo"} {
		_, err := reconcileTenant(t, r, name)
		require.NoError(t, err)
	}

	routes := &gatewayv1.HTTPRouteList{}
	require.NoError(t, c.List(context.Background(), routes))
	require.Len(t, routes.Items, 2)

	for _, route := range routes.Items {
		tenant := route.Labels[tenancyv1alpha1.LabelTenant]
		require.Equal(t, "tenant-"+tenant, route.Namespace)
		require.Equal(t, []gatewayv1.Hostname{gatewayv1.Hostname(tenant + ".know-me.tools")}, route.Spec.Hostnames)
		require.NotContains(t, route.Spec.Hostnames, gatewayv1.Hostname("derp.know-me.tools"))
	}
}

// A route edited out of band (hostname pointed at another tenant, backend
// swapped) is restored on the next reconcile.
func TestRouteDriftRestored(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	r := newReconciler(t, c)

	_, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	ctx := context.Background()
	route := getRoute(t, c)
	route.Spec.Hostnames = []gatewayv1.Hostname{"bravo.know-me.tools"}
	route.Spec.Rules[0].BackendRefs[0].Name = "something-else"
	require.NoError(t, c.Update(ctx, route))

	_, err = reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	restored := getRoute(t, c)
	desired := workload.HTTPRoute("alpha", alphaNS, "alpha.know-me.tools", workload.DefaultGatewayRef())
	require.Equal(t, desired.Spec.Hostnames, restored.Spec.Hostnames)
	require.True(t, routeSpecInSync(&restored.Spec, &desired.Spec))
	requireCondition(t, getTenant(t, c, "alpha"), tenancyv1alpha1.ConditionRouteReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
}

// A converged route is not rewritten: fields the API server defaults or a
// newer Gateway API adds are not drift.
func TestRouteConvergedIsNotRewritten(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	r := newReconciler(t, c)

	_, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	ctx := context.Background()
	route := getRoute(t, c)
	route.Spec.Rules[0].Timeouts = &gatewayv1.HTTPRouteTimeouts{Request: ptr.To(gatewayv1.Duration("0s"))}
	require.NoError(t, c.Update(ctx, route))
	version := getRoute(t, c).ResourceVersion

	_, err = reconcileTenant(t, r, "alpha")
	require.NoError(t, err)
	require.Equal(t, version, getRoute(t, c).ResourceVersion)
}

// The parent reference follows --gateway / --gateway-listener.
func TestRouteUsesConfiguredGateway(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	r := newReconciler(t, c)
	r.RouteGateway = workload.GatewayRef{Namespace: "edge", Name: "public", Listener: "tenants-https"}

	_, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	parent := getRoute(t, c).Spec.ParentRefs[0]
	require.Equal(t, "edge", string(*parent.Namespace))
	require.Equal(t, "public", string(parent.Name))
	require.Equal(t, "tenants-https", string(*parent.SectionName))
	requireCondition(t, getTenant(t, c, "alpha"), tenancyv1alpha1.ConditionRouteReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
}

// noGatewayAPI fails every HTTPRoute call the way a client does when the
// CRDs are not installed.
func noGatewayAPI() interceptor.Funcs {
	noMatch := func(obj client.Object) error {
		if _, ok := obj.(*gatewayv1.HTTPRoute); !ok {
			return nil
		}

		return &meta.NoKindMatchError{
			GroupKind:        HTTPRouteGroupKind,
			SearchedVersions: []string{"v1"},
		}
	}

	funcs := kubeletInterceptor()
	create := funcs.Create
	funcs.Create = func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
		if err := noMatch(obj); err != nil {
			return err
		}

		return create(ctx, c, obj, opts...)
	}
	funcs.Get = func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
		if err := noMatch(obj); err != nil {
			return err
		}

		return c.Get(ctx, key, obj, opts...)
	}

	return funcs
}

// Without the Gateway API CRDs every earlier stage still converges and
// RouteReady names the missing API; nothing is retried in a hot loop.
func TestRouteGatewayAPIMissing(t *testing.T) {
	c := newFakeClientWith(t, noGatewayAPI(), newTenant("alpha"))
	r := newReconciler(t, c)

	res, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err, "a missing API is reported, not returned as a transient error")
	require.Equal(t, permanentFailureRequeue, res.RequeueAfter)

	tenant := getTenant(t, c, "alpha")
	requireCondition(t, tenant, tenancyv1alpha1.ConditionInstanceReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionRouteReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonGatewayAPIUnavailable)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionAdminKeyReady, metav1.ConditionUnknown, tenancyv1alpha1.ReasonPending)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonStageFailed)
	require.Contains(t, meta.FindStatusCondition(tenant.Status.Conditions, tenancyv1alpha1.ConditionRouteReady).Message,
		"gateway.networking.k8s.io/v1")
}

// A client whose scheme lacks the Gateway API types reports the same
// reason (the not-registered error is wrapped by upsert).
func TestIsMissingAPI(t *testing.T) {
	notRegistered := runtime.NewNotRegisteredErrForKind("test", schema.GroupVersionKind{
		Group: gatewayv1.GroupName, Version: "v1", Kind: "HTTPRoute",
	})

	require.True(t, isMissingAPI(fmt.Errorf("get: %w", notRegistered)))
	require.True(t, isMissingAPI(fmt.Errorf("create: %w", &meta.NoKindMatchError{GroupKind: HTTPRouteGroupKind})))
	require.False(t, isMissingAPI(errors.New("connection refused")))
	require.False(t, isMissingAPI(nil))
}

// Without a Gateway controller the route exists but the tenant is not
// Ready; it is polled, not failed.
func TestRouteProgressingWithoutGatewayController(t *testing.T) {
	funcs := kubeletInterceptor()
	create := funcs.Create
	funcs.Create = func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
		if route, ok := obj.(*gatewayv1.HTTPRoute); ok {
			return c.Create(ctx, route, opts...) // no status: nobody reports
		}

		return create(ctx, c, obj, opts...)
	}

	c := newFakeClientWith(t, funcs, newTenant("alpha"))
	r := newReconciler(t, c)

	res, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)
	require.Equal(t, instanceProgressRequeue, res.RequeueAfter)

	tenant := getTenant(t, c, "alpha")
	requireCondition(t, tenant, tenancyv1alpha1.ConditionRouteReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonRouteProgressing)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonStageFailed)
	require.NotNil(t, getRoute(t, c), "the route is created even before the Gateway reports")
}

// The Gateway's refusal is surfaced with its reason.
func TestRouteNotAccepted(t *testing.T) {
	funcs := kubeletInterceptor()
	create := funcs.Create
	funcs.Create = func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
		if route, ok := obj.(*gatewayv1.HTTPRoute); ok {
			route.Status.Parents = []gatewayv1.RouteParentStatus{
				routeParentStatus(route.Spec.ParentRefs[0], route.Generation, metav1.ConditionFalse,
					string(gatewayv1.RouteReasonNotAllowedByListeners)),
			}

			return c.Create(ctx, route, opts...)
		}

		return create(ctx, c, obj, opts...)
	}

	c := newFakeClientWith(t, funcs, newTenant("alpha"))
	r := newReconciler(t, c)

	res, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)
	require.Equal(t, permanentFailureRequeue, res.RequeueAfter)

	tenant := getTenant(t, c, "alpha")
	requireCondition(t, tenant, tenancyv1alpha1.ConditionRouteReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonRouteNotAccepted)
	require.Contains(t, meta.FindStatusCondition(tenant.Status.Conditions, tenancyv1alpha1.ConditionRouteReady).Message,
		string(gatewayv1.RouteReasonNotAllowedByListeners))
}

// Status for another Gateway or listener does not count.
func TestFindParentStatus(t *testing.T) {
	gw := workload.DefaultGatewayRef()
	other := workload.GatewayRef{Namespace: "envoy-gateway-system", Name: "tenants", Listener: "http"}

	parents := []gatewayv1.RouteParentStatus{
		routeParentStatus(other.ParentRef(), 1, metav1.ConditionTrue, "Accepted"),
	}
	require.Nil(t, findParentStatus(parents, gw))

	parents = append(parents, routeParentStatus(gw.ParentRef(), 1, metav1.ConditionTrue, "Accepted"))
	require.Equal(t, &parents[1], findParentStatus(parents, gw))
}

// An invalid Gateway reference is a configuration error, not an API call.
func TestRouteInvalidGatewayRef(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	r := newReconciler(t, c)
	r.RouteGateway = workload.GatewayRef{Namespace: "Bad", Name: "tenants", Listener: "https"}

	_, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	requireCondition(t, getTenant(t, c, "alpha"), tenancyv1alpha1.ConditionRouteReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonConfigInvalid)
}
