package controller

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
)

// Unit tests for late Gateway API discovery (D-02). The envtest scenario
// DB-2 is in route_discovery_envtest_test.go.

// httpRouteGVK is the kind the deferred watch looks for.
var httpRouteGVK = schema.GroupVersionKind{Group: gatewayv1.GroupName, Version: "v1", Kind: "HTTPRoute"}

// testRouteWatch returns a routeWatch over a mapper that does not serve
// HTTPRoute yet (install adds it) and a counter of watch starts.
func testRouteWatch() (w *routeWatch, install func(), starts *atomic.Int32) {
	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{{Group: gatewayv1.GroupName, Version: "v1"}})
	starts = &atomic.Int32{}

	w = &routeWatch{
		mapper: mapper,
		start: func() error {
			starts.Add(1)

			return nil
		},
	}

	return w, func() { mapper.Add(httpRouteGVK, meta.RESTScopeNamespace) }, starts
}

func TestRouteWatch_StartsOnceTheAPIIsServed(t *testing.T) {
	w, install, starts := testRouteWatch()

	available, err := w.ensure()
	require.NoError(t, err)
	require.False(t, available)
	require.False(t, w.isStarted())
	require.Zero(t, starts.Load())

	install()

	available, err = w.ensure()
	require.NoError(t, err)
	require.True(t, available)
	require.True(t, w.isStarted())

	available, err = w.ensure()
	require.NoError(t, err)
	require.True(t, available)
	require.Equal(t, int32(1), starts.Load(), "the watch is started once")
}

// Concurrent reconciles start the watch at most once.
func TestRouteWatch_ConcurrentEnsureStartsOnce(t *testing.T) {
	w, install, starts := testRouteWatch()
	install()

	var wg sync.WaitGroup

	for range 8 {
		wg.Go(func() {
			available, err := w.ensure()
			assert.NoError(t, err)
			assert.True(t, available)
		})
	}

	wg.Wait()
	require.Equal(t, int32(1), starts.Load())
}

// A watch that fails to start is retried by a later reconcile.
func TestRouteWatch_StartFailureIsRetried(t *testing.T) {
	w, install, _ := testRouteWatch()
	install()

	fail := true
	starts := 0
	w.start = func() error {
		starts++
		if fail {
			return errors.New("informer unavailable")
		}

		return nil
	}

	_, err := w.ensure()
	require.Error(t, err)
	require.False(t, w.isStarted())

	fail = false
	available, err := w.ensure()
	require.NoError(t, err)
	require.True(t, available)
	require.Equal(t, 2, starts)
}

// failingMapper fails every mapping with a non-NoMatch error (discovery
// unreachable).
type failingMapper struct{ meta.RESTMapper }

func (failingMapper) RESTMapping(schema.GroupKind, ...string) (*meta.RESTMapping, error) {
	return nil, errors.New("discovery unavailable")
}

// A discovery failure is an error (retried with backoff), not a verdict
// that the API is missing.
func TestRouteWatch_DiscoveryErrorIsNotAbsence(t *testing.T) {
	w, _, starts := testRouteWatch()
	w.mapper = failingMapper{RESTMapper: w.mapper}

	available, err := w.ensure()
	require.Error(t, err)
	require.False(t, available)
	require.Zero(t, starts.Load())
}

// The route stage converges once the API appears, without a new reconciler
// (scenario "CRDs installed after start", on the fake client).
func TestEnsureRoute_ConvergesAfterLateDiscovery(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	r := newReconciler(t, c)
	r.GatewayAPIRecheck = 2 * time.Second

	w, install, starts := testRouteWatch()
	r.routeWatch = w

	res, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)
	require.Equal(t, 2*time.Second, res.RequeueAfter)
	requireCondition(t, getTenant(t, c, "alpha"), tenancyv1alpha1.ConditionRouteReady,
		metav1.ConditionFalse, tenancyv1alpha1.ReasonGatewayAPIUnavailable)

	routes := &gatewayv1.HTTPRouteList{}
	require.NoError(t, c.List(context.Background(), routes))
	require.Empty(t, routes.Items, "no route is written before the API is discovered")

	install()

	_, err = reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	tenant := getTenant(t, c, "alpha")
	requireCondition(t, tenant, tenancyv1alpha1.ConditionRouteReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
	require.Equal(t, int32(1), starts.Load())
}

// DB-2's negative control on the fake client: with re-discovery disabled
// the stage stays GatewayAPIUnavailable although the API is now served.
func TestEnsureRoute_RediscoveryDisabled(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	r := newReconciler(t, c)
	r.DisableGatewayAPIRediscovery = true

	w, install, starts := testRouteWatch()
	r.routeWatch = w

	install()

	for range 2 {
		_, err := reconcileTenant(t, r, "alpha")
		require.NoError(t, err)
	}

	requireCondition(t, getTenant(t, c, "alpha"), tenancyv1alpha1.ConditionRouteReady,
		metav1.ConditionFalse, tenancyv1alpha1.ReasonGatewayAPIUnavailable)
	require.Zero(t, starts.Load())
}
