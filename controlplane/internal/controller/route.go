package controller

import (
	"context"
	"errors"
	"fmt"

	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/utils/ptr"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/workload"
)

// HTTPRouteGroupKind identifies the Gateway API HTTPRoute (v1). cmd/operator
// checks for it at start to decide whether to watch HTTPRoutes.
var HTTPRouteGroupKind = schema.GroupKind{Group: gatewayv1.GroupName, Kind: "HTTPRoute"}

// DefaultGatewayControllerName is the controllerName Envoy Gateway's
// default GatewayClass controller writes into route parent status. Only
// status written under the expected controllerName counts as acceptance:
// another controller reporting on the same parent reference must not make
// a tenant Ready.
//
// The name is configured (TenantReconciler.GatewayControllerName,
// --gateway-controller-name) rather than derived from the Gateway's
// GatewayClass: deriving it would need cluster-wide read access to
// GatewayClasses and Gateways the operator does not otherwise own, and a
// GatewayClass edit would silently change which status the operator trusts.
const DefaultGatewayControllerName = "gateway.envoyproxy.io/gatewayclass-controller"

// maxGatewayMessage bounds the Gateway controller's condition message
// copied into the tenant's RouteReady message.
const maxGatewayMessage = 256

// gatewayRef is the shared Gateway listener; a zero RouteGateway means
// workload.DefaultGatewayRef().
func (r *TenantReconciler) gatewayRef() workload.GatewayRef {
	if r.RouteGateway.IsZero() {
		return workload.DefaultGatewayRef()
	}

	return r.RouteGateway
}

// gatewayControllerName is the controllerName whose route status counts;
// empty GatewayControllerName means DefaultGatewayControllerName.
func (r *TenantReconciler) gatewayControllerName() gatewayv1.GatewayController {
	if r.GatewayControllerName == "" {
		return DefaultGatewayControllerName
	}

	return gatewayv1.GatewayController(r.GatewayControllerName)
}

// isMissingAPI reports errors meaning the Gateway API is not served: the
// CRD is not installed (no REST mapping), or, for a client built without
// the Gateway API types, the kind is not registered in its scheme.
// runtime.IsNotRegisteredError does not look through wrapping, so the chain
// is walked here.
func isMissingAPI(err error) bool {
	for e := err; e != nil; e = errors.Unwrap(e) {
		if meta.IsNoMatchError(e) || runtime.IsNotRegisteredError(e) {
			return true
		}
	}

	return false
}

// RBAC for the route stage: HTTPRoutes are watched cluster-wide (read only)
// to restore drift and to notice the Gateway's acceptance. Writing the
// tenant HTTPRoute is granted only inside tenant namespaces, by ClusterRole
// controlplane-tenant-workload (internal/tenantrbac; security review 6.4,
// B1).
//
// +kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=httproutes,verbs=get;list;watch

// ensureRoute converges HTTPRoute headscale in the tenant namespace: the
// hostname <name>.<base-domain>, attached to the shared Gateway listener,
// forwarding to Service headscale on the http port. It succeeds once the
// Gateway reports the route Accepted with ResolvedRefs.
func (r *TenantReconciler) ensureRoute(ctx context.Context, tenant *tenancyv1alpha1.Tenant) stageResult {
	gw := r.gatewayRef()
	if err := gw.Validate(); err != nil {
		return configInvalid(err)
	}

	// The Gateway API may have been installed after the operator started
	// (D-02): re-discover it and start the HTTPRoute watch before writing.
	if res, ready := r.ensureRouteWatch(ctx); !ready {
		return res
	}

	ids := r.identifiers(tenant.Name)
	desired := workload.HTTPRoute(tenant.Name, ids.Namespace, ids.Hostname, gw)
	existing := &gatewayv1.HTTPRoute{}

	err := r.upsert(ctx, desired, existing,
		func() bool { return routeSpecInSync(&existing.Spec, &desired.Spec) },
		func() { existing.Spec = desired.Spec })

	switch {
	case isMissingAPI(err):
		return gatewayAPIUnavailable(r.gatewayAPIRecheck())
	case err != nil:
		return apiError("apply HTTPRoute "+workload.RouteName+" in "+ids.Namespace, err)
	}

	// upsert leaves existing empty when it created desired: a new route has
	// no status yet.
	route := existing
	if route.Name == "" {
		route = desired
	}

	return r.routeAcceptance(route, gw, ids.Hostname)
}

// routeAcceptance turns the Gateway controller's report on our parent
// reference into the stage result. Only conditions written by the expected
// controller for the route's current generation count: after a spec update
// the previous generation's Accepted=True is still in status until the
// Gateway re-evaluates, and must not make the tenant Ready.
func (r *TenantReconciler) routeAcceptance(route *gatewayv1.HTTPRoute, gw workload.GatewayRef, hostname string) stageResult {
	controllerName := r.gatewayControllerName()

	parent := findParentStatus(route.Status.Parents, gw, controllerName)
	if parent == nil {
		return stageResult{
			reason: tenancyv1alpha1.ReasonRouteProgressing,
			message: fmt.Sprintf("HTTPRoute %s/%s for %s is waiting for Gateway %s (controller %s) to report on it",
				route.Namespace, route.Name, hostname, gw, controllerName),
			requeueAfter: instanceProgressRequeue,
		}
	}

	for _, condType := range []gatewayv1.RouteConditionType{gatewayv1.RouteConditionAccepted, gatewayv1.RouteConditionResolvedRefs} {
		cond := meta.FindStatusCondition(parent.Conditions, string(condType))

		switch {
		case cond == nil:
			return stageResult{
				reason: tenancyv1alpha1.ReasonRouteProgressing,
				message: fmt.Sprintf("HTTPRoute %s/%s: Gateway %s has not reported %s yet",
					route.Namespace, route.Name, gw, condType),
				requeueAfter: instanceProgressRequeue,
			}
		case cond.ObservedGeneration != route.Generation:
			return stageResult{
				reason: tenancyv1alpha1.ReasonRouteProgressing,
				message: fmt.Sprintf("HTTPRoute %s/%s: Gateway %s has not reported %s for generation %d yet (last observed %d)",
					route.Namespace, route.Name, gw, condType, route.Generation, cond.ObservedGeneration),
				requeueAfter: instanceProgressRequeue,
			}
		case cond.Status != metav1.ConditionTrue:
			return stageResult{
				reason: tenancyv1alpha1.ReasonRouteNotAccepted,
				message: fmt.Sprintf("HTTPRoute %s/%s: Gateway %s reports %s=%s (%s): %s",
					route.Namespace, route.Name, gw, condType, cond.Status, cond.Reason, truncate(cond.Message, maxGatewayMessage)),
				requeueAfter: permanentFailureRequeue,
			}
		}
	}

	return succeeded(fmt.Sprintf("https://%s routed by Gateway %s to Service %s/%s", hostname, gw, route.Namespace, workload.ServiceName))
}

// findParentStatus returns the status the expected Gateway controller
// wrote for our parent reference, matching controller name, namespace, name
// and listener. Entries written by other controllers for the same parent
// are ignored.
func findParentStatus(parents []gatewayv1.RouteParentStatus, gw workload.GatewayRef, controllerName gatewayv1.GatewayController) *gatewayv1.RouteParentStatus {
	for i := range parents {
		if parents[i].ControllerName != controllerName {
			continue
		}

		ref := parents[i].ParentRef

		if string(ref.Name) != gw.Name {
			continue
		}

		if ref.Namespace == nil || string(*ref.Namespace) != gw.Namespace {
			continue
		}

		if ref.SectionName != nil && string(*ref.SectionName) != gw.Listener {
			continue
		}

		return &parents[i]
	}

	return nil
}

// routeSpecInSync compares only the fields the operator owns: parent
// references, hostnames and the rules' matches, filters and backends.
// Fields the API server or a newer Gateway API version may add or default
// (timeouts, retry, session persistence, useDefaultGateways) do not count
// as drift, so a converged route is never rewritten in a loop.
//
// Inside the compared fields, values the API server fills in by default
// (parentRef group and kind, backendRef group, kind and weight, the default
// path match, match types) are normalized on both sides first, so a
// server-defaulted route and a desired route that leaves them unset compare
// equal (final review W-09). Neither input is modified.
func routeSpecInSync(have, want *gatewayv1.HTTPRouteSpec) bool {
	if !equality.Semantic.DeepEqual(normalizedParentRefs(have.ParentRefs), normalizedParentRefs(want.ParentRefs)) ||
		!equality.Semantic.DeepEqual(have.Hostnames, want.Hostnames) ||
		len(have.Rules) != len(want.Rules) {
		return false
	}

	for i := range want.Rules {
		h, w := have.Rules[i], want.Rules[i]

		sameRule := equality.Semantic.DeepEqual(normalizedMatches(h.Matches), normalizedMatches(w.Matches)) &&
			equality.Semantic.DeepEqual(h.Filters, w.Filters) &&
			equality.Semantic.DeepEqual(normalizedBackendRefs(h.BackendRefs), normalizedBackendRefs(w.BackendRefs))
		if !sameRule {
			return false
		}
	}

	return true
}

// Gateway API v1 defaults (kubebuilder:default markers of the CRDs).
const (
	defaultParentKind  gatewayv1.Kind = "Gateway"
	defaultBackendKind gatewayv1.Kind = "Service"
	defaultPathValue                  = "/"
	defaultWeight      int32          = 1
)

// normalizedParentRefs returns copies of refs with group and kind defaulted.
func normalizedParentRefs(refs []gatewayv1.ParentReference) []gatewayv1.ParentReference {
	out := make([]gatewayv1.ParentReference, len(refs))

	for i := range refs {
		ref := *refs[i].DeepCopy()
		if ref.Group == nil {
			ref.Group = ptr.To(gatewayv1.Group(gatewayv1.GroupName))
		}

		if ref.Kind == nil {
			ref.Kind = ptr.To(defaultParentKind)
		}

		out[i] = ref
	}

	return out
}

// normalizedMatches returns copies of matches with the server defaults
// applied: no matches means one PathPrefix "/" match, a match without a
// path gets that path, and path, header and query parameter match types
// default to PathPrefix and Exact.
func normalizedMatches(matches []gatewayv1.HTTPRouteMatch) []gatewayv1.HTTPRouteMatch {
	if len(matches) == 0 {
		return []gatewayv1.HTTPRouteMatch{{Path: defaultPathMatch()}}
	}

	out := make([]gatewayv1.HTTPRouteMatch, len(matches))

	for i := range matches {
		m := *matches[i].DeepCopy()

		switch {
		case m.Path == nil:
			m.Path = defaultPathMatch()
		default:
			if m.Path.Type == nil {
				m.Path.Type = ptr.To(gatewayv1.PathMatchPathPrefix)
			}

			if m.Path.Value == nil {
				m.Path.Value = ptr.To(defaultPathValue)
			}
		}

		for j := range m.Headers {
			if m.Headers[j].Type == nil {
				m.Headers[j].Type = ptr.To(gatewayv1.HeaderMatchExact)
			}
		}

		for j := range m.QueryParams {
			if m.QueryParams[j].Type == nil {
				m.QueryParams[j].Type = ptr.To(gatewayv1.QueryParamMatchExact)
			}
		}

		out[i] = m
	}

	return out
}

func defaultPathMatch() *gatewayv1.HTTPPathMatch {
	return &gatewayv1.HTTPPathMatch{
		Type:  ptr.To(gatewayv1.PathMatchPathPrefix),
		Value: ptr.To(defaultPathValue),
	}
}

// normalizedBackendRefs returns copies of refs with group (core), kind
// (Service) and weight (1) defaulted.
func normalizedBackendRefs(refs []gatewayv1.HTTPBackendRef) []gatewayv1.HTTPBackendRef {
	out := make([]gatewayv1.HTTPBackendRef, len(refs))

	for i := range refs {
		ref := *refs[i].DeepCopy()
		if ref.Group == nil {
			ref.Group = ptr.To(gatewayv1.Group(""))
		}

		if ref.Kind == nil {
			ref.Kind = ptr.To(defaultBackendKind)
		}

		if ref.Weight == nil {
			ref.Weight = ptr.To(defaultWeight)
		}

		out[i] = ref
	}

	return out
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}

	return s[:n] + "…"
}
