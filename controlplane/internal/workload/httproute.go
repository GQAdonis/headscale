package workload

import (
	"errors"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/utils/ptr"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/juanfont/headscale/controlplane/internal/hsconfig"
)

// RouteName is the tenant's HTTPRoute inside tenant-<name>.
const RouteName = "headscale"

// ErrRouteConfig reports an invalid GatewayRef.
var ErrRouteConfig = errors.New("invalid tenant route configuration")

// GatewayRef names the shared Gateway listener tenant routes attach to.
type GatewayRef struct {
	Namespace string
	Name      string
	// Listener is the Gateway listener (sectionName) for tenant hostnames.
	Listener string
}

// DefaultGatewayRef is the Gateway shipped in deploy/components/gateway.
func DefaultGatewayRef() GatewayRef {
	return GatewayRef{Namespace: DefaultGatewayNamespace, Name: DefaultGatewayName, Listener: DefaultGatewayListener}
}

// IsZero reports whether no field is set.
func (g GatewayRef) IsZero() bool { return g == GatewayRef{} }

func (g GatewayRef) String() string {
	return fmt.Sprintf("%s/%s (listener %s)", g.Namespace, g.Name, g.Listener)
}

// Validate checks the names Gateway API accepts.
func (g GatewayRef) Validate() error {
	if errs := validation.IsDNS1123Label(g.Namespace); len(errs) > 0 {
		return fmt.Errorf("%w: gateway namespace %q", ErrRouteConfig, g.Namespace)
	}

	if errs := validation.IsDNS1123Subdomain(g.Name); len(errs) > 0 {
		return fmt.Errorf("%w: gateway name %q", ErrRouteConfig, g.Name)
	}

	if errs := validation.IsDNS1123Subdomain(g.Listener); len(errs) > 0 {
		return fmt.Errorf("%w: gateway listener %q", ErrRouteConfig, g.Listener)
	}

	return nil
}

// ParentRef is the HTTPRoute parent reference to the Gateway listener,
// with every field the API server would default set explicitly so the
// reconciler can compare specs without a defaulting round trip.
func (g GatewayRef) ParentRef() gatewayv1.ParentReference {
	return gatewayv1.ParentReference{
		Group:       ptr.To(gatewayv1.Group(gatewayv1.GroupName)),
		Kind:        ptr.To(gatewayv1.Kind("Gateway")),
		Namespace:   ptr.To(gatewayv1.Namespace(g.Namespace)),
		Name:        gatewayv1.ObjectName(g.Name),
		SectionName: ptr.To(gatewayv1.SectionName(g.Listener)),
	}
}

// HTTPRoute routes exactly the tenant's hostname to its headscale Service
// on the http port. It lives in the tenant namespace and references the
// Service there, so no ReferenceGrant is involved, and it has a single
// PathPrefix "/" rule: /ts2021 (Noise upgrade), /api/v1, /health, /key and
// the OIDC/web paths all reach the same instance.
//
// The protocol upgrade itself (tailscale-control-protocol) is enabled by the
// Gateway's BackendTrafficPolicy (deploy/components/gateway), not per route.
func HTTPRoute(tenant, namespace, hostname string, gw GatewayRef) *gatewayv1.HTTPRoute {
	return &gatewayv1.HTTPRoute{
		TypeMeta: metav1.TypeMeta{APIVersion: gatewayv1.GroupVersion.String(), Kind: "HTTPRoute"},
		ObjectMeta: metav1.ObjectMeta{
			Name:      RouteName,
			Namespace: namespace,
			Labels:    CommonLabels(tenant),
		},
		Spec: gatewayv1.HTTPRouteSpec{
			CommonRouteSpec: gatewayv1.CommonRouteSpec{ParentRefs: []gatewayv1.ParentReference{gw.ParentRef()}},
			Hostnames:       []gatewayv1.Hostname{gatewayv1.Hostname(hostname)},
			Rules: []gatewayv1.HTTPRouteRule{{
				Matches: []gatewayv1.HTTPRouteMatch{{
					Path: &gatewayv1.HTTPPathMatch{
						Type:  ptr.To(gatewayv1.PathMatchPathPrefix),
						Value: ptr.To("/"),
					},
				}},
				BackendRefs: []gatewayv1.HTTPBackendRef{{
					BackendRef: gatewayv1.BackendRef{
						BackendObjectReference: gatewayv1.BackendObjectReference{
							Group: ptr.To(gatewayv1.Group("")),
							Kind:  ptr.To(gatewayv1.Kind("Service")),
							Name:  gatewayv1.ObjectName(ServiceName),
							Port:  ptr.To(gatewayv1.PortNumber(hsconfig.HTTPPort)),
						},
						Weight: ptr.To[int32](1),
					},
				}},
			}},
		},
	}
}
