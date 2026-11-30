package controller

import (
	"context"
	"fmt"
	"slices"
	"time"

	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
)

// Per-tenant RBAC (security review 6.4, B1). The operator's ClusterRole
// carries no write access to namespaced workload objects; it binds
// ClusterRole TenantWorkloadClusterRole (internal/tenantrbac) to its own
// ServiceAccount inside each tenant namespace. Admission policy
// controlplane-operator-rolebinding-scope pins every RoleBinding the
// operator writes to exactly this shape.
const (
	// OperatorRoleBindingName is the RoleBinding in every tenant namespace.
	OperatorRoleBindingName = "controlplane-operator"
	// TenantWorkloadClusterRole is the ClusterRole it binds.
	TenantWorkloadClusterRole = "controlplane-tenant-workload"
	// DefaultOperatorServiceAccount is the operator's ServiceAccount name.
	DefaultOperatorServiceAccount = "controlplane-operator"
	// DefaultOperatorNamespace is the namespace deploy/base installs into.
	DefaultOperatorNamespace = "controlplane-system"

	// rbacPropagationRequeue retries a namespace whose RoleBinding was just
	// created but is not yet visible to the API server's authorizer.
	rbacPropagationRequeue = 2 * time.Second
)

// operatorServiceAccount is the subject of tenant RoleBindings.
func (r *TenantReconciler) operatorServiceAccount() types.NamespacedName {
	sa := r.OperatorServiceAccount
	if sa.Name == "" {
		sa.Name = DefaultOperatorServiceAccount
	}

	if sa.Namespace == "" {
		sa.Namespace = DefaultOperatorNamespace
	}

	return sa
}

// TenantRoleBinding renders RoleBinding controlplane-operator in a tenant
// namespace: ClusterRole controlplane-tenant-workload for the operator's
// ServiceAccount only.
func TenantRoleBinding(namespace, tenant string, sa types.NamespacedName) *rbacv1.RoleBinding {
	return &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:      OperatorRoleBindingName,
			Namespace: namespace,
			Labels:    tenantLabels(tenant),
		},
		RoleRef: rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     "ClusterRole",
			Name:     TenantWorkloadClusterRole,
		},
		Subjects: []rbacv1.Subject{{
			Kind:      rbacv1.ServiceAccountKind,
			Name:      sa.Name,
			Namespace: sa.Namespace,
		}},
	}
}

// ensureTenantRBAC creates or restores the tenant RoleBinding. created
// reports whether this call created it, so the caller can tell RBAC
// propagation from a real denial. A RoleBinding whose roleRef differs is
// never repaired (roleRef is immutable and something else wrote it):
// NamespaceReady goes False with RBACConflict.
func (r *TenantReconciler) ensureTenantRBAC(ctx context.Context, namespace string, tenant *tenancyv1alpha1.Tenant) (bool, stageResult) {
	desired := TenantRoleBinding(namespace, tenant.Name, r.operatorServiceAccount())
	existing := &rbacv1.RoleBinding{}

	err := r.APIReader.Get(ctx, client.ObjectKeyFromObject(desired), existing)
	switch {
	case apierrors.IsNotFound(err):
		if err := r.Create(ctx, desired); err != nil {
			return false, apiError("create RoleBinding "+namespace+"/"+desired.Name, err)
		}

		logf.FromContext(ctx).Info("bound tenant workload role", "namespace", namespace,
			"roleBinding", desired.Name, "clusterRole", TenantWorkloadClusterRole)

		return true, succeeded("")
	case err != nil:
		return false, apiError("get RoleBinding "+namespace+"/"+desired.Name, err)
	}

	if existing.RoleRef != desired.RoleRef {
		return false, stageResult{
			reason: tenancyv1alpha1.ReasonRBACConflict,
			message: fmt.Sprintf("RoleBinding %s/%s references %s %s, not ClusterRole %s; delete it to let the operator recreate it",
				namespace, existing.Name, existing.RoleRef.Kind, existing.RoleRef.Name, TenantWorkloadClusterRole),
			requeueAfter: permanentFailureRequeue,
		}
	}

	if slices.Equal(existing.Subjects, desired.Subjects) && containsAll(existing.Labels, desired.Labels) {
		return false, succeeded("")
	}

	updated := existing.DeepCopy()
	updated.Subjects = desired.Subjects
	updated.Labels = merged(existing.Labels, desired.Labels)

	if err := r.Update(ctx, updated); err != nil {
		return false, apiError("restore RoleBinding "+namespace+"/"+desired.Name, err)
	}

	logf.FromContext(ctx).Info("restored drifted tenant RoleBinding", "namespace", namespace, "roleBinding", desired.Name)

	return false, succeeded("")
}

// awaitingRBAC turns a Forbidden answer right after the tenant RoleBinding
// was created into a short requeue instead of an error: the authorizer
// observes new bindings asynchronously.
func awaitingRBAC(res stageResult, rbacCreated bool) stageResult {
	if res.ok || !rbacCreated || res.err == nil || !apierrors.IsForbidden(res.err) {
		return res
	}

	return stageResult{
		reason:       tenancyv1alpha1.ReasonAPIError,
		message:      "waiting for RoleBinding " + OperatorRoleBindingName + " to take effect",
		requeueAfter: rbacPropagationRequeue,
	}
}
