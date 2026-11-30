package controller

import (
	"context"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/workload"
)

// Suspend and resume (tenant-suspend-resume, tenant-instance "Suspend and
// resume").
//
// While spec.suspend is true and the Tenant is not being deleted:
//   - the namespace, address, database and route stages converge as usual,
//     so Secrets, the allocation and the route are kept (the Gateway
//     answers without a backend);
//   - the instance stage renders the Deployment with 0 replicas and reports
//     InstanceReady=False/Suspended, which is not a stage failure;
//   - the admin-key and pre-auth stages, which need a running instance, are
//     not run at all: no key is checked, minted, rotated or expired, and
//     their conditions are never set to a failure reason;
//   - Suspended=True/Suspended and Ready=False/Suspended.
//
// Clearing spec.suspend renders 1 replica on the same PVC; once the
// Deployment is available the key stages verify the stored keys under the
// existing rules, so a stored key that is still valid is kept and nothing
// is minted. A deleting Tenant never reaches the stages (Reconcile hands it
// to reconcileDelete first), so spec.suspend cannot scale it back up.

// The Suspended=False reason after spec.suspend is cleared is
// tenancyv1alpha1.ReasonResumed. The condition is only written for a Tenant
// that has been suspended, so tenants that never were carry no Suspended
// condition.

// isSuspended reports whether spec.suspend applies: deletion takes
// precedence over it.
func isSuspended(tenant *tenancyv1alpha1.Tenant) bool {
	return tenant.Spec.Suspend && tenant.DeletionTimestamp.IsZero()
}

// suspendedInstance is the instance stage result for a suspended tenant
// whose Deployment has been converged to 0 replicas. It is not a failure:
// runStages goes on to the route stage.
func suspendedInstance(namespace string, d *appsv1.Deployment) stageResult {
	return stageResult{
		reason: tenancyv1alpha1.ReasonSuspended,
		message: fmt.Sprintf("Deployment %s/%s scaled to 0 replicas while spec.suspend is true (%d running); PVC, Secrets and database are kept",
			namespace, workload.DeploymentName, d.Status.Replicas),
		suspended: true,
	}
}

// reportSuspension writes the Suspended condition: True while suspended,
// False/Resumed once a previously suspended Tenant is resumed.
func (r *TenantReconciler) reportSuspension(tenant *tenancyv1alpha1.Tenant, suspended bool) {
	if suspended {
		r.setCondition(tenant, tenancyv1alpha1.ConditionSuspended, metav1.ConditionTrue, tenancyv1alpha1.ReasonSuspended,
			"spec.suspend is true: the instance is scaled to 0 and relay admission is denied; all data is kept")

		return
	}

	if meta.FindStatusCondition(tenant.Status.Conditions, tenancyv1alpha1.ConditionSuspended) != nil {
		r.setCondition(tenant, tenancyv1alpha1.ConditionSuspended, metav1.ConditionFalse, tenancyv1alpha1.ReasonResumed,
			"spec.suspend is false: the instance runs with 1 replica")
	}
}

// skipWhileSuspended records a stage that needs a running instance and was
// not run. A True condition keeps its last value (the stored key was valid
// when last checked and is checked again on resume); anything else becomes
// Unknown/Suspended, so the condition never carries a failure reason while
// the tenant is suspended.
func (r *TenantReconciler) skipWhileSuspended(tenant *tenancyv1alpha1.Tenant, condType string) {
	if meta.IsStatusConditionTrue(tenant.Status.Conditions, condType) {
		return
	}

	r.setCondition(tenant, condType, metav1.ConditionUnknown, tenancyv1alpha1.ReasonSuspended,
		"not checked while spec.suspend is true: this stage needs a running instance")
}

// scaleDownSuspended is the fallback when an earlier stage failed before
// the instance stage could render 0 replicas: suspend still stops the
// instance. It acts only when NamespaceReady is True: the namespace stage
// runs first on every reconcile, so True means it has just proved the
// namespace belongs to this Tenant.
func (r *TenantReconciler) scaleDownSuspended(ctx context.Context, tenant *tenancyv1alpha1.Tenant) error {
	if !meta.IsStatusConditionTrue(tenant.Status.Conditions, tenancyv1alpha1.ConditionNamespaceReady) {
		return nil
	}

	namespace := r.identifiers(tenant.Name).Namespace

	scaled, err := r.scaleDeploymentToZero(ctx, namespace)
	if err != nil {
		return fmt.Errorf("suspend: %w", err)
	}

	if scaled {
		logf.FromContext(ctx).Info("scaled suspended tenant to 0 before its instance stage", "namespace", namespace)
	}

	return nil
}
