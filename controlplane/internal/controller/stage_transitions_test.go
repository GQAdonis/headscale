package controller

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
)

// Final review W-10 test debt: stage failure and readiness transitions. A
// Ready tenant whose database stage starts failing reports every later
// stage Pending and Ready False naming the failed stage, then returns to
// Ready when the stage recovers.
func TestStageFailureAndRecoveryTransitions(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	fp := &fakeProvisioner{}
	r := newDatabaseReconciler(t, c, fp)

	_, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)
	requireCondition(t, getTenant(t, c, "alpha"), tenancyv1alpha1.ConditionReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)

	fp.setErr(errors.New("connect to postgres: connection refused"))

	_, err = reconcileTenant(t, r, "alpha")
	require.Error(t, err)

	tenant := getTenant(t, c, "alpha")
	requireCondition(t, tenant, tenancyv1alpha1.ConditionNamespaceReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionAddressesAllocated, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionDatabaseReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonDatabaseUnavailable)

	for _, later := range []string{
		tenancyv1alpha1.ConditionInstanceReady,
		tenancyv1alpha1.ConditionRouteReady,
		tenancyv1alpha1.ConditionAdminKeyReady,
		tenancyv1alpha1.ConditionPreAuthKeyReady,
	} {
		requireCondition(t, tenant, later, metav1.ConditionUnknown, tenancyv1alpha1.ReasonPending)
		require.Equal(t, "waiting for "+tenancyv1alpha1.ConditionDatabaseReady,
			meta.FindStatusCondition(tenant.Status.Conditions, later).Message)
	}

	requireCondition(t, tenant, tenancyv1alpha1.ConditionReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonStageFailed)
	require.Contains(t, meta.FindStatusCondition(tenant.Status.Conditions, tenancyv1alpha1.ConditionReady).Message,
		tenancyv1alpha1.ConditionDatabaseReady)

	fp.setErr(nil)

	_, err = reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	tenant = getTenant(t, c, "alpha")
	for _, cond := range tenant.Status.Conditions {
		require.Equal(t, metav1.ConditionTrue, cond.Status, "%s after recovery: %s", cond.Type, cond.Message)
	}
}
