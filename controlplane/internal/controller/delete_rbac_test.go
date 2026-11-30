package controller

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/workload"
)

// requireRoleBindingForRouteDelete makes the fake client behave like the
// real authorizer for quiesce: deleting the tenant HTTPRoute is Forbidden
// while the namespace has no operator RoleBinding.
func requireRoleBindingForRouteDelete(ctx context.Context, c client.WithWatch, obj client.Object) error {
	if _, ok := obj.(*gatewayv1.HTTPRoute); !ok {
		return nil
	}

	key := types.NamespacedName{Namespace: obj.GetNamespace(), Name: OperatorRoleBindingName}

	err := c.Get(ctx, key, &rbacv1.RoleBinding{})
	if apierrors.IsNotFound(err) {
		return apierrors.NewForbidden(schema.GroupResource{Group: gatewayv1.GroupName, Resource: "httproutes"},
			obj.GetName(), errNoRoleBinding)
	}

	return err
}

var errNoRoleBinding = errors.New("no RoleBinding " + OperatorRoleBindingName)

func (h *deleteHarness) setDeleteHook(hook func(ctx context.Context, c client.WithWatch, obj client.Object) error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.deleteHook = hook
}

func (h *deleteHarness) roleBinding() (*rbacv1.RoleBinding, error) {
	rb := &rbacv1.RoleBinding{}
	err := h.c.Get(context.Background(), types.NamespacedName{Namespace: h.nsName, Name: OperatorRoleBindingName}, rb)

	return rb, err
}

// An owned namespace that lost its RoleBinding (crash between namespace
// creation and binding, or an admin removed it) still quiesces: the binding
// is restored first, so the route delete is no longer Forbidden.
func TestDeleteQuiesceRestoresMissingRoleBinding(t *testing.T) {
	h := newDeleteHarness(t, newTenant("alpha"))
	requireCondition(t, h.tenant(), tenancyv1alpha1.ConditionReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)

	rb, err := h.roleBinding()
	require.NoError(t, err)
	require.NoError(t, h.c.Delete(context.Background(), rb))

	h.setDeleteHook(requireRoleBindingForRouteDelete)
	h.delete()

	_, err = h.reconcile()
	require.NoError(t, err)
	requireCondition(t, h.tenant(), tenancyv1alpha1.ConditionDeleting, metav1.ConditionTrue, tenancyv1alpha1.ReasonGracePeriod)

	restored, err := h.roleBinding()
	require.NoError(t, err, "RoleBinding restored by quiesce")
	want := TenantRoleBinding(h.nsName, h.name, h.r.operatorServiceAccount())
	require.Equal(t, want.RoleRef, restored.RoleRef)
	require.Equal(t, want.Subjects, restored.Subjects)

	err = h.c.Get(context.Background(), types.NamespacedName{Namespace: h.nsName, Name: workload.RouteName}, &gatewayv1.HTTPRoute{})
	require.True(t, apierrors.IsNotFound(err), "HTTPRoute removed, got %v", err)

	d := &appsv1.Deployment{}
	require.NoError(t, h.c.Get(context.Background(), types.NamespacedName{Namespace: h.nsName, Name: workload.DeploymentName}, d))
	require.Equal(t, int32(0), *d.Spec.Replicas, "Deployment scaled to 0")
}

// A RoleBinding the operator cannot repair (foreign roleRef) fails the
// quiesce with a message naming the binding; nothing is silently skipped.
func TestDeleteQuiesceRBACConflictIsError(t *testing.T) {
	h := newDeleteHarness(t, newTenant("alpha"))

	rb, err := h.roleBinding()
	require.NoError(t, err)
	require.NoError(t, h.c.Delete(context.Background(), rb))

	foreign := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Namespace: h.nsName, Name: OperatorRoleBindingName},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "view"},
	}
	require.NoError(t, h.c.Create(context.Background(), foreign))

	h.delete()

	_, err = h.reconcile()
	require.Error(t, err)
	require.ErrorContains(t, err, "before quiesce")
	require.ErrorContains(t, err, OperatorRoleBindingName)

	cond := deletingCondition(t, h.tenant())
	require.Equal(t, metav1.ConditionFalse, cond.Status)
	require.Contains(t, cond.Message, "before quiesce")
}

// The RoleBinding is never created in a namespace the Tenant does not own.
func TestDeleteQuiesceNoRoleBindingInForeignNamespace(t *testing.T) {
	squatter := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "tenant-alpha", Labels: map[string]string{"owner": "someone-else"}}}
	h := newDeleteHarness(t, newTenant("alpha"), squatter)

	_, err := h.roleBinding()
	require.True(t, apierrors.IsNotFound(err), "precondition: no RoleBinding in a foreign namespace, got %v", err)

	h.delete()

	_, err = h.reconcile()
	require.NoError(t, err)

	_, err = h.roleBinding()
	require.True(t, apierrors.IsNotFound(err), "quiesce must not bind in a foreign namespace, got %v", err)
}
