package controller

import (
	"context"
	"fmt"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/source"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
)

// DefaultGatewayAPIRecheck is how often a Tenant waiting for the Gateway
// API is reconciled again while the API is absent. Each recheck costs one
// discovery request, and only while the API is missing (D-02).
const DefaultGatewayAPIRecheck = 30 * time.Second

// routeWatch starts the HTTPRoute watch once the Gateway API is served. It
// exists only when the controller was set up without the watch (the
// Gateway API was missing at operator start); once started it is never
// consulted again.
//
// Late discovery (D-02): the manager's dynamic RESTMapper re-reads API
// discovery when a group is not known, so asking it for the HTTPRoute
// mapping on every reconcile that finds the API absent notices CRDs
// installed after start. The informer is created by the manager's cache,
// whose default label selector already restricts it to operator-managed
// objects (cmd/operator).
type routeWatch struct {
	mapper meta.RESTMapper
	start  func() error

	mu      sync.Mutex
	started bool
}

// newRouteWatch prepares the deferred HTTPRoute watch of ctrl.
func newRouteWatch(mapper meta.RESTMapper, informers cache.Cache, ctrl controller.Controller) *routeWatch {
	return &routeWatch{
		mapper: mapper,
		start: func() error {
			return ctrl.Watch(source.Kind[client.Object](informers, &gatewayv1.HTTPRoute{},
				handler.EnqueueRequestsFromMapFunc(tenantForObject)))
		},
	}
}

// isStarted reports whether the HTTPRoute watch is running.
func (w *routeWatch) isStarted() bool {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.started
}

// ensure discovers the Gateway API and starts the watch when it is served.
// available is false while HTTPRoute is not served. Concurrent reconciles
// start the watch at most once.
func (w *routeWatch) ensure() (available bool, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.started {
		return true, nil
	}

	_, err = w.mapper.RESTMapping(HTTPRouteGroupKind, gatewayv1.GroupVersion.Version)
	switch {
	case meta.IsNoMatchError(err):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("discover %s: %w", gatewayv1.GroupVersion, err)
	}

	if err := w.start(); err != nil {
		return false, fmt.Errorf("start HTTPRoute watch: %w", err)
	}

	w.started = true

	return true, nil
}

// ensureRouteWatch reports whether the route stage may go on. Without a
// deferred watch (the watch was registered at setup, or a test drives the
// reconciler directly) it always may; otherwise the Gateway API is
// re-discovered unless DisableGatewayAPIRediscovery is set.
func (r *TenantReconciler) ensureRouteWatch(ctx context.Context) (stageResult, bool) {
	if r.routeWatch == nil || r.routeWatch.isStarted() {
		return stageResult{}, true
	}

	if r.DisableGatewayAPIRediscovery {
		return gatewayAPIUnavailable(r.gatewayAPIRecheck()), false
	}

	available, err := r.routeWatch.ensure()
	switch {
	case err != nil:
		return apiError("discover the Gateway API", err), false
	case !available:
		return gatewayAPIUnavailable(r.gatewayAPIRecheck()), false
	}

	logf.FromContext(ctx).Info("Gateway API discovered after start; watching HTTPRoutes",
		"groupVersion", gatewayv1.GroupVersion.String())

	return stageResult{}, true
}

// gatewayAPIRecheck is GatewayAPIRecheck or DefaultGatewayAPIRecheck.
func (r *TenantReconciler) gatewayAPIRecheck() time.Duration {
	if r.GatewayAPIRecheck > 0 {
		return r.GatewayAPIRecheck
	}

	return DefaultGatewayAPIRecheck
}

// gatewayAPIUnavailable is RouteReady while HTTPRoute is not served. It is
// rechecked after requeue rather than treated as permanent: the API can be
// installed at any time.
func gatewayAPIUnavailable(after time.Duration) stageResult {
	return stageResult{
		reason: tenancyv1alpha1.ReasonGatewayAPIUnavailable,
		message: fmt.Sprintf("the Gateway API (%s, %s) is not installed; install it with Envoy Gateway",
			HTTPRouteGroupKind, gatewayv1.GroupVersion),
		requeueAfter: after,
	}
}
