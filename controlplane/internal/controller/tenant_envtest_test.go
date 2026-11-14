package controller

import (
	"context"
	"fmt"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/ipam"
	"github.com/juanfont/headscale/controlplane/internal/workload"
)

const (
	envTimeout = 30 * time.Second
	envTick    = 100 * time.Millisecond
)

// Each envtest test uses its own tenant names: the shared manager holds a
// deleted Tenant for the default grace period, so tenants accumulate in the
// shared API server for the life of the suite.

func createTenant(t *testing.T, c client.Client, name string) {
	t.Helper()
	require.NoError(t, c.Create(context.Background(), newTenant(name)))
}

// waitReady waits for the Tenant's Ready condition to be True and returns it.
func waitReady(t *testing.T, c client.Client, name string) *tenancyv1alpha1.Tenant {
	t.Helper()

	tenant := &tenancyv1alpha1.Tenant{}

	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		assert.NoError(ct, c.Get(context.Background(), types.NamespacedName{Name: name}, tenant))
		assert.True(ct, meta.IsStatusConditionTrue(tenant.Status.Conditions, tenancyv1alpha1.ConditionReady),
			"tenant %s not Ready: %+v", name, tenant.Status.Conditions)
	}, envTimeout, envTick)

	return tenant
}

func TestEnvTenantProvisioning(t *testing.T) {
	s := requireEnvSuite(t)
	ctx := context.Background()

	createTenant(t, s.client, "env-team-a")
	tenant := waitReady(t, s.client, "env-team-a")

	require.True(t, controllerutil.ContainsFinalizer(tenant, tenancyv1alpha1.DeletionGuardFinalizer))
	require.Equal(t, "tenant-env-team-a", tenant.Status.Namespace)
	require.Equal(t, "hs_env_team_a", tenant.Status.DatabaseName)
	require.Equal(t, "env-team-a.know-me.tools", tenant.Status.Hostname)
	require.Equal(t, "env-team-a.ts.know-me.tools", tenant.Status.MagicDNSBaseDomain)
	require.Equal(t, tenant.Generation, tenant.Status.ObservedGeneration)

	pool := ipam.DefaultPool()
	v4 := netip.MustParsePrefix(tenant.Status.IPv4Prefix)
	v6 := netip.MustParsePrefix(tenant.Status.IPv6Prefix)
	require.Equal(t, 22, v4.Bits())
	require.True(t, pool.IPv4.Prefix.Contains(v4.Addr()), "%s outside %s", v4, pool.IPv4.Prefix)
	require.Equal(t, 64, v6.Bits())
	require.True(t, pool.IPv6.Prefix.Contains(v6.Addr()), "%s outside %s", v6, pool.IPv6.Prefix)

	ns := &corev1.Namespace{}
	require.NoError(t, s.client.Get(ctx, types.NamespacedName{Name: "tenant-env-team-a"}, ns))
	require.Equal(t, "env-team-a", ns.Labels[tenancyv1alpha1.LabelTenant])

	np := &networkingv1.NetworkPolicy{}
	require.NoError(t, s.client.Get(ctx, types.NamespacedName{Namespace: "tenant-env-team-a", Name: DefaultDenyPolicyName}, np))
	require.Equal(t, DefaultDenyNetworkPolicy("tenant-env-team-a", "env-team-a").Spec.PolicyTypes, np.Spec.PolicyTypes)
}

// SC-8: five Tenants applied together all become Ready with pairwise
// disjoint prefixes.
func TestEnvFiveConcurrentCreatesAreDisjoint(t *testing.T) {
	s := requireEnvSuite(t)

	names := make([]string, 5)
	for i := range names {
		names[i] = fmt.Sprintf("env-burst-%d", i)
	}

	var wg sync.WaitGroup

	errs := make(chan error, len(names))

	for _, name := range names {
		wg.Go(func() {
			errs <- s.client.Create(context.Background(), newTenant(name))
		})
	}

	wg.Wait()
	close(errs)

	for err := range errs {
		require.NoError(t, err)
	}

	allocs := map[string]ipam.Allocation{}
	for _, name := range names {
		allocs[name] = statusAllocation(waitReady(t, s.client, name))
	}

	require.NoError(t, ipam.CheckDisjoint(allocs))

	// Disjoint from every other tenant in the cluster too.
	all := &tenancyv1alpha1.TenantList{}
	require.NoError(t, s.client.List(context.Background(), all))

	every := map[string]ipam.Allocation{}
	for i := range all.Items {
		if a := statusAllocation(&all.Items[i]); !a.IsZero() {
			every[all.Items[i].Name] = a
		}
	}

	require.NoError(t, ipam.CheckDisjoint(every))
}

// A fresh reconciler and allocator (an operator restart) keep the prefixes.
func TestEnvRestartKeepsPrefixes(t *testing.T) {
	s := requireEnvSuite(t)

	createTenant(t, s.client, "env-restart")
	before := waitReady(t, s.client, "env-restart")

	alloc, err := ipam.NewAllocator(s.client, s.client, envLedgerKey)
	require.NoError(t, err)

	restarted := &TenantReconciler{
		Client:         s.client,
		APIReader:      s.client,
		Allocator:      alloc,
		AdminSecret:    fakeAdminSecretKey,
		NewProvisioner: envProvisioner.factory,
	}
	s.fakes.wire(restarted)
	_, err = restarted.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "env-restart"}})
	require.NoError(t, err)

	after := waitReady(t, s.client, "env-restart")
	require.Equal(t, before.Status.IPv4Prefix, after.Status.IPv4Prefix)
	require.Equal(t, before.Status.IPv6Prefix, after.Status.IPv6Prefix)
}

// Spec "Delete requested" / LC-1 on the shared manager (default grace
// period): the deleted Tenant is quiesced at once (Deployment at 0 replicas,
// HTTPRoute gone, Deleting=True/GracePeriod, purge-after recorded) and its
// namespace and data are kept.
func TestEnvDeleteQuiesces(t *testing.T) {
	s := requireEnvSuite(t)
	ctx := context.Background()

	createTenant(t, s.client, "env-delete")
	waitReady(t, s.client, "env-delete")

	require.NoError(t, s.client.Delete(ctx, newTenant("env-delete")))
	deletedAt := time.Now()

	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		tenant := &tenancyv1alpha1.Tenant{}
		if !assert.NoError(ct, s.client.Get(ctx, types.NamespacedName{Name: "env-delete"}, tenant), "tenant must still exist") {
			return
		}

		assert.False(ct, tenant.DeletionTimestamp.IsZero())

		cond := meta.FindStatusCondition(tenant.Status.Conditions, tenancyv1alpha1.ConditionDeleting)
		if assert.NotNil(ct, cond) {
			assert.Equal(ct, metav1.ConditionTrue, cond.Status)
			assert.Equal(ct, tenancyv1alpha1.ReasonGracePeriod, cond.Reason)
		}

		if assert.NotNil(ct, tenant.Status.PurgeAfter) {
			assert.WithinDuration(ct, deletedAt.Add(DefaultDeletionGracePeriod), tenant.Status.PurgeAfter.Time, time.Minute)
			assert.Equal(ct, tenant.Status.PurgeAfter.UTC().Format(time.RFC3339), tenant.Annotations[tenancyv1alpha1.AnnotationPurgeAfter])
		}

		d := &appsv1.Deployment{}
		if assert.NoError(ct, s.client.Get(ctx, types.NamespacedName{Namespace: "tenant-env-delete", Name: workload.DeploymentName}, d)) {
			assert.Equal(ct, int32(0), *d.Spec.Replicas)
		}

		err := s.client.Get(ctx, types.NamespacedName{Namespace: "tenant-env-delete", Name: workload.RouteName}, &gatewayv1.HTTPRoute{})
		assert.True(ct, apierrors.IsNotFound(err), "HTTPRoute must be gone, got %v", err)
	}, envTimeout, envTick)

	ns := &corev1.Namespace{}
	require.NoError(t, s.client.Get(ctx, types.NamespacedName{Name: "tenant-env-delete"}, ns))
	require.True(t, ns.DeletionTimestamp.IsZero(), "tenant namespace must not be deleted during the grace period")
	require.NoError(t, s.client.Get(ctx, types.NamespacedName{Namespace: "tenant-env-delete", Name: DefaultDenyPolicyName},
		&networkingv1.NetworkPolicy{}))
	require.NoError(t, s.client.Get(ctx, types.NamespacedName{Namespace: "tenant-env-delete", Name: DatabaseSecretName},
		&corev1.Secret{}))
}

func TestEnvNamespaceConflictKeepsTenantNotReady(t *testing.T) {
	s := requireEnvSuite(t)
	ctx := context.Background()

	squatter := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "tenant-env-squat", Labels: map[string]string{"owner": "someone-else"}}}
	require.NoError(t, s.client.Create(ctx, squatter))

	createTenant(t, s.client, "env-squat")

	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		tenant := &tenancyv1alpha1.Tenant{}
		if !assert.NoError(ct, s.client.Get(ctx, types.NamespacedName{Name: "env-squat"}, tenant)) {
			return
		}

		nsCond := meta.FindStatusCondition(tenant.Status.Conditions, tenancyv1alpha1.ConditionNamespaceReady)
		if assert.NotNil(ct, nsCond) {
			assert.Equal(ct, tenancyv1alpha1.ReasonNamespaceConflict, nsCond.Reason)
		}

		assert.True(ct, meta.IsStatusConditionFalse(tenant.Status.Conditions, tenancyv1alpha1.ConditionReady))
	}, envTimeout, envTick)
}

func TestEnvDefaultDenyDriftIsRestored(t *testing.T) {
	s := requireEnvSuite(t)
	ctx := context.Background()

	createTenant(t, s.client, "env-drift")
	waitReady(t, s.client, "env-drift")

	key := types.NamespacedName{Namespace: "tenant-env-drift", Name: DefaultDenyPolicyName}
	np := &networkingv1.NetworkPolicy{}
	require.NoError(t, s.client.Get(ctx, key, np))

	np.Spec.Ingress = []networkingv1.NetworkPolicyIngressRule{{}}
	require.NoError(t, s.client.Update(ctx, np))

	require.EventuallyWithT(t, func(ct *assert.CollectT) {
		got := &networkingv1.NetworkPolicy{}
		if assert.NoError(ct, s.client.Get(ctx, key, got)) {
			assert.Empty(ct, got.Spec.Ingress)
		}
	}, envTimeout, envTick)
}
