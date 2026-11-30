package verify

import (
	"context"
	"errors"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
)

// Threat model L10: a cached admit checks only its own tenant's
// eligibility; it neither lists every tenant nor reaches a tenant.
func TestCachedAdmitLooksUpOneTenant(t *testing.T) {
	key := testKey(400)
	alpha := keyTenant(t, key)
	lister := &staticLister{targets: []Target{alpha.target("alpha"), keyTenant(t).target("bravo")}}
	f, _ := newTestFanout(t, lister, fastConfig())

	require.True(t, f.Decide(context.Background(), Request{NodeKey: key}).Allow)

	lists := lister.calls.Load()

	for range 3 {
		require.Equal(t, Decision{Allow: true, Reason: ReasonCache}, f.Decide(context.Background(), Request{NodeKey: key}))
	}

	require.Equal(t, lists, lister.calls.Load(), "a cache hit lists no tenants")
	require.Equal(t, int32(3), lister.eligibleCalls.Load(), "one single-tenant lookup per cache hit")
	require.Equal(t, int32(1), alpha.calls.Load())
}

// Threat model L10: the per-Source limiter runs before the cache, so a
// client over its rate is denied even for a cached key, and the denied
// request costs no eligibility lookup.
func TestRateLimitAppliesBeforeCachedAdmit(t *testing.T) {
	key := testKey(401)
	alpha := keyTenant(t, key)
	lister := &staticLister{targets: []Target{alpha.target("alpha")}}

	cfg := fastConfig()
	cfg.PerSourceRate, cfg.PerSourceBurst = 0.001, 2
	f, m := newTestFanout(t, lister, cfg)

	source := netip.MustParseAddr("198.51.100.9")

	require.True(t, f.Decide(context.Background(), Request{NodeKey: key, Source: source}).Allow)
	require.Equal(t, Decision{Allow: true, Reason: ReasonCache},
		f.Decide(context.Background(), Request{NodeKey: key, Source: source}))

	eligible := lister.eligibleCalls.Load()

	require.Equal(t, Decision{Reason: ReasonRateLimited}, f.Decide(context.Background(), Request{NodeKey: key, Source: source}))
	require.Equal(t, eligible, lister.eligibleCalls.Load(), "a rate-limited request does no lookup")
	require.InDelta(t, 1, counter(m.Decisions, DecisionDeny, ReasonRateLimited), 0)

	other := netip.MustParseAddr("198.51.100.10")
	require.Equal(t, Decision{Allow: true, Reason: ReasonCache}, f.Decide(context.Background(), Request{NodeKey: key, Source: other}),
		"another client keeps its own budget")
}

// KubeTenantLister.TenantEligible agrees with ReadyTenants for one tenant,
// reads that tenant by name (never a list), and returns read errors so the
// caller fails closed.
func TestKubeTenantListerTenantEligible(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, tenancyv1alpha1.AddToScheme(scheme))

	now := metav1.Now()

	deleting := tenantWithReady("gamma", metav1.ConditionTrue)
	deleting.DeletionTimestamp = &now
	deleting.Finalizers = []string{tenancyv1alpha1.DeletionGuardFinalizer}

	suspended := tenantWithReady("alpha", metav1.ConditionTrue)
	suspended.Spec.Suspend = true

	var lists int

	reader := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		deleting, suspended,
		tenantWithReady("bravo", metav1.ConditionTrue),
		tenantWithReady("charlie", metav1.ConditionFalse),
		tenantWithReady("derp", metav1.ConditionTrue), // reserved name
	).WithInterceptorFuncs(interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			lists++

			return c.List(ctx, list, opts...)
		},
	}).Build()

	lister := KubeTenantLister{Reader: reader}

	for tenant, want := range map[string]bool{
		"bravo":   true,
		"charlie": false, // not Ready
		"gamma":   false, // deleting
		"alpha":   false, // suspended
		"missing": false,
		"derp":    false,
	} {
		got, err := lister.TenantEligible(context.Background(), tenant)
		require.NoError(t, err, tenant)
		require.Equal(t, want, got, tenant)
	}

	require.Zero(t, lists, "eligibility of one tenant never lists")

	boom := errors.New("cache not synced")
	failing := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return boom
		},
	}).Build()

	got, err := KubeTenantLister{Reader: failing}.TenantEligible(context.Background(), "bravo")
	require.ErrorIs(t, err, boom)
	require.False(t, got)
}
