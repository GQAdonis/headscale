package controller

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	"github.com/juanfont/headscale/controlplane/internal/workload"
)

// Final review W-09: the route drift predicate must treat values the API
// server fills in by default as matching, in either direction, and must
// still see every real change.

// minimalRouteSpec is the desired route with every server-defaulted field
// left unset, as a renderer that omits defaults would produce it.
func minimalRouteSpec() gatewayv1.HTTPRouteSpec {
	spec := workload.HTTPRoute("alpha", alphaNS, "alpha.know-me.tools", workload.DefaultGatewayRef()).Spec

	spec.ParentRefs[0].Group = nil
	spec.ParentRefs[0].Kind = nil
	spec.Rules[0].Matches = nil
	spec.Rules[0].BackendRefs[0].Group = nil
	spec.Rules[0].BackendRefs[0].Kind = nil
	spec.Rules[0].BackendRefs[0].Weight = nil

	return spec
}

// serverDefaultedRouteSpec is the desired route as the API server returns it
// after defaulting, including defaults on match fields the operator does
// not set.
func serverDefaultedRouteSpec() gatewayv1.HTTPRouteSpec {
	spec := workload.HTTPRoute("alpha", alphaNS, "alpha.know-me.tools", workload.DefaultGatewayRef()).Spec

	spec.ParentRefs[0].Group = ptr.To(gatewayv1.Group(gatewayv1.GroupName))
	spec.ParentRefs[0].Kind = ptr.To(gatewayv1.Kind("Gateway"))
	spec.Rules[0].Matches = []gatewayv1.HTTPRouteMatch{{
		Path: &gatewayv1.HTTPPathMatch{Type: ptr.To(gatewayv1.PathMatchPathPrefix), Value: ptr.To("/")},
	}}
	spec.Rules[0].BackendRefs[0].Group = ptr.To(gatewayv1.Group(""))
	spec.Rules[0].BackendRefs[0].Kind = ptr.To(gatewayv1.Kind("Service"))
	spec.Rules[0].BackendRefs[0].Weight = ptr.To[int32](1)

	return spec
}

func TestRouteSpecInSync_ServerDefaults(t *testing.T) {
	tests := []struct {
		name   string
		have   func() gatewayv1.HTTPRouteSpec
		want   func() gatewayv1.HTTPRouteSpec
		inSync bool
	}{
		{name: "defaulted route, minimal desired", have: serverDefaultedRouteSpec, want: minimalRouteSpec, inSync: true},
		{name: "minimal route, defaulted desired", have: minimalRouteSpec, want: serverDefaultedRouteSpec, inSync: true},
		{
			name: "path match without type or value",
			have: func() gatewayv1.HTTPRouteSpec {
				spec := serverDefaultedRouteSpec()
				spec.Rules[0].Matches = []gatewayv1.HTTPRouteMatch{{Path: &gatewayv1.HTTPPathMatch{}}}

				return spec
			},
			want: serverDefaultedRouteSpec, inSync: true,
		},
		{
			name: "match without path",
			have: func() gatewayv1.HTTPRouteSpec {
				spec := serverDefaultedRouteSpec()
				spec.Rules[0].Matches = []gatewayv1.HTTPRouteMatch{{}}

				return spec
			},
			want: minimalRouteSpec, inSync: true,
		},
		{
			name: "hostname changed",
			have: func() gatewayv1.HTTPRouteSpec {
				spec := serverDefaultedRouteSpec()
				spec.Hostnames = []gatewayv1.Hostname{"bravo.know-me.tools"}

				return spec
			},
			want: minimalRouteSpec,
		},
		{
			name: "weight changed",
			have: func() gatewayv1.HTTPRouteSpec {
				spec := serverDefaultedRouteSpec()
				spec.Rules[0].BackendRefs[0].Weight = ptr.To[int32](2)

				return spec
			},
			want: minimalRouteSpec,
		},
		{
			name: "path narrowed",
			have: func() gatewayv1.HTTPRouteSpec {
				spec := serverDefaultedRouteSpec()
				spec.Rules[0].Matches[0].Path.Value = ptr.To("/api")

				return spec
			},
			want: minimalRouteSpec,
		},
		{
			name: "backend kind changed",
			have: func() gatewayv1.HTTPRouteSpec {
				spec := serverDefaultedRouteSpec()
				spec.Rules[0].BackendRefs[0].Kind = ptr.To(gatewayv1.Kind("ServiceImport"))

				return spec
			},
			want: minimalRouteSpec,
		},
		{
			name: "extra header match",
			have: func() gatewayv1.HTTPRouteSpec {
				spec := serverDefaultedRouteSpec()
				spec.Rules[0].Matches[0].Headers = []gatewayv1.HTTPHeaderMatch{{Name: "X-Tenant", Value: "bravo"}}

				return spec
			},
			want: minimalRouteSpec,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			have, want := tt.have(), tt.want()
			haveBefore, wantBefore := *have.DeepCopy(), *want.DeepCopy()

			require.Equal(t, tt.inSync, routeSpecInSync(&have, &want))
			require.Equal(t, haveBefore, have, "the comparison must not modify its inputs")
			require.Equal(t, wantBefore, want, "the comparison must not modify its inputs")
		})
	}
}

// Header and query parameter match types default to Exact.
func TestRouteSpecInSync_MatchTypeDefaults(t *testing.T) {
	withMatch := func(exact bool) gatewayv1.HTTPRouteSpec {
		spec := serverDefaultedRouteSpec()
		header := gatewayv1.HTTPHeaderMatch{Name: "X-A", Value: "1"}
		query := gatewayv1.HTTPQueryParamMatch{Name: "a", Value: "1"}

		if exact {
			header.Type = ptr.To(gatewayv1.HeaderMatchExact)
			query.Type = ptr.To(gatewayv1.QueryParamMatchExact)
		}

		spec.Rules[0].Matches[0].Headers = []gatewayv1.HTTPHeaderMatch{header}
		spec.Rules[0].Matches[0].QueryParams = []gatewayv1.HTTPQueryParamMatch{query}

		return spec
	}

	have, want := withMatch(true), withMatch(false)
	require.True(t, routeSpecInSync(&have, &want))
}

// Spec "Defaulted route left alone": a stored route that differs from the
// desired one only in how defaulted fields are represented is never
// updated, however often the Tenant is reconciled.
func TestRouteDefaultedFieldsAreNotDrift(t *testing.T) {
	var routeUpdates atomic.Int32

	funcs := kubeletInterceptor()
	update := funcs.Update
	funcs.Update = func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
		if _, ok := obj.(*gatewayv1.HTTPRoute); ok {
			routeUpdates.Add(1)
		}

		if update != nil {
			return update(ctx, c, obj, opts...)
		}

		return c.Update(ctx, obj, opts...)
	}
	c := newFakeClientWith(t, funcs, newTenant("alpha"))
	r := newReconciler(t, c)

	_, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	// Store the route in the other representation of the same defaults;
	// the counter is reset after this test-side write.
	ctx := context.Background()
	route := getRoute(t, c)
	route.Spec = minimalRouteSpec()
	markRouteAccepted(route)
	require.NoError(t, c.Update(ctx, route))

	routeUpdates.Store(0)
	version := getRoute(t, c).ResourceVersion

	for range 3 {
		_, err := reconcileTenant(t, r, "alpha")
		require.NoError(t, err)
	}

	require.Zero(t, routeUpdates.Load(), "a route differing only in defaulted fields must not be updated")
	require.Equal(t, version, getRoute(t, c).ResourceVersion)
}
