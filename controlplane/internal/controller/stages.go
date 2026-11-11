package controller

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/netip"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/ipam"
	"github.com/juanfont/headscale/controlplane/internal/naming"
)

// Pod Security Admission labels on tenant namespaces. Tenant workloads
// (headscale) run non-root, so the restricted profile is enforced.
const (
	labelPSAEnforce        = "pod-security.kubernetes.io/enforce"
	labelPSAEnforceVersion = "pod-security.kubernetes.io/enforce-version"
	psaRestricted          = "restricted"
	psaLatest              = "latest"
)

func namespaceLabels(tenant string) map[string]string {
	labels := tenantLabels(tenant)
	labels[labelPSAEnforce] = psaRestricted
	labels[labelPSAEnforceVersion] = psaLatest

	return labels
}

func apiError(action string, err error) stageResult {
	return stageResult{
		reason:  tenancyv1alpha1.ReasonAPIError,
		message: fmt.Sprintf("%s: %v", action, err),
		err:     fmt.Errorf("%s: %w", action, err),
	}
}

// ensureNamespace creates and labels tenant-<name> and its default-deny
// NetworkPolicy. A pre-existing namespace that is not labelled for this
// tenant is never adopted: it may belong to someone else.
func (r *TenantReconciler) ensureNamespace(ctx context.Context, tenant *tenancyv1alpha1.Tenant) stageResult {
	nsName := naming.Derive(tenant.Name).Namespace
	ns := &corev1.Namespace{}

	err := r.APIReader.Get(ctx, client.ObjectKey{Name: nsName}, ns)
	switch {
	case apierrors.IsNotFound(err):
		ns = &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: nsName, Labels: namespaceLabels(tenant.Name)}}
		if err := r.Create(ctx, ns); err != nil {
			return apiError("create namespace "+nsName, err)
		}

		logf.FromContext(ctx).Info("created tenant namespace", "namespace", nsName)
	case err != nil:
		return apiError("get namespace "+nsName, err)
	}

	if owner := ns.Labels[tenancyv1alpha1.LabelTenant]; owner != tenant.Name {
		return stageResult{
			reason: tenancyv1alpha1.ReasonNamespaceConflict,
			message: fmt.Sprintf("namespace %s exists and is not labelled %s=%s; it will not be adopted",
				nsName, tenancyv1alpha1.LabelTenant, tenant.Name),
			requeueAfter: permanentFailureRequeue,
		}
	}

	if !ns.DeletionTimestamp.IsZero() {
		return stageResult{
			reason:       tenancyv1alpha1.ReasonNamespaceTerminating,
			message:      fmt.Sprintf("namespace %s is terminating", nsName),
			requeueAfter: namespaceBusyRequeue,
		}
	}

	if res := r.ensureNamespaceLabels(ctx, ns, tenant.Name); !res.ok {
		return res
	}

	return r.ensureDefaultDeny(ctx, nsName, tenant.Name)
}

// ensureNamespaceLabels restores any desired label that was removed or
// changed, leaving labels added by others untouched.
func (r *TenantReconciler) ensureNamespaceLabels(ctx context.Context, ns *corev1.Namespace, tenant string) stageResult {
	want := namespaceLabels(tenant)

	missing := false
	for k, v := range want {
		if ns.Labels[k] != v {
			missing = true

			break
		}
	}

	if !missing {
		return succeeded("")
	}

	patched := ns.DeepCopy()
	patched.Labels = maps.Clone(ns.Labels)

	if patched.Labels == nil {
		patched.Labels = map[string]string{}
	}

	maps.Copy(patched.Labels, want)

	if err := r.Patch(ctx, patched, client.MergeFrom(ns)); err != nil {
		return apiError("label namespace "+ns.Name, err)
	}

	return succeeded("")
}

// ensureDefaultDeny creates the default-deny NetworkPolicy, and restores its
// spec and labels if they drifted. Weakening it would break isolation.
func (r *TenantReconciler) ensureDefaultDeny(ctx context.Context, namespace, tenant string) stageResult {
	desired := DefaultDenyNetworkPolicy(namespace, tenant)
	existing := &networkingv1.NetworkPolicy{}

	err := r.APIReader.Get(ctx, client.ObjectKeyFromObject(desired), existing)
	switch {
	case apierrors.IsNotFound(err):
		if err := r.Create(ctx, desired); err != nil {
			return apiError("create default-deny NetworkPolicy", err)
		}

		return succeeded(fmt.Sprintf("namespace %s with default-deny NetworkPolicy", namespace))
	case err != nil:
		return apiError("get default-deny NetworkPolicy", err)
	}

	labelsOK := true
	for k, v := range desired.Labels {
		if existing.Labels[k] != v {
			labelsOK = false
		}
	}

	if labelsOK && equality.Semantic.DeepEqual(existing.Spec, desired.Spec) {
		return succeeded(fmt.Sprintf("namespace %s with default-deny NetworkPolicy", namespace))
	}

	updated := existing.DeepCopy()
	updated.Spec = desired.Spec
	updated.Labels = maps.Clone(existing.Labels)

	if updated.Labels == nil {
		updated.Labels = map[string]string{}
	}

	maps.Copy(updated.Labels, desired.Labels)

	if err := r.Update(ctx, updated); err != nil {
		return apiError("restore default-deny NetworkPolicy", err)
	}

	logf.FromContext(ctx).Info("restored drifted default-deny NetworkPolicy", "namespace", namespace)

	return succeeded(fmt.Sprintf("namespace %s with default-deny NetworkPolicy", namespace))
}

// ensureAddresses allocates (or re-reads) the tenant's prefixes and records
// them in status. Prefixes held in other Tenants' statuses are passed as
// claimed so they are never handed out, even if the ledger lost them.
func (r *TenantReconciler) ensureAddresses(ctx context.Context, tenant *tenancyv1alpha1.Tenant) stageResult {
	tenants := &tenancyv1alpha1.TenantList{}
	if err := r.List(ctx, tenants); err != nil {
		return apiError("list tenants", err)
	}

	var claimed []ipam.Allocation

	for i := range tenants.Items {
		other := &tenants.Items[i]
		if other.Name == tenant.Name {
			continue
		}

		if a := statusAllocation(other); !a.IsZero() {
			claimed = append(claimed, a)
		}
	}

	alloc, err := r.Allocator.Allocate(ctx, ipam.Request{
		Tenant:  tenant.Name,
		Current: statusAllocation(tenant),
		Claimed: claimed,
	})

	switch {
	case errors.Is(err, ipam.ErrPoolExhausted):
		tenant.Status.IPv4Prefix = ""
		tenant.Status.IPv6Prefix = ""

		return stageResult{
			reason:       tenancyv1alpha1.ReasonPoolExhausted,
			message:      err.Error(),
			requeueAfter: permanentFailureRequeue,
		}
	case errors.Is(err, ipam.ErrPoolMismatch), errors.Is(err, ipam.ErrLedgerCorrupt):
		return stageResult{
			reason:       tenancyv1alpha1.ReasonAllocationFailed,
			message:      err.Error(),
			requeueAfter: permanentFailureRequeue,
		}
	case err != nil:
		return apiError("allocate prefixes", err)
	}

	tenant.Status.IPv4Prefix = alloc.IPv4.String()
	tenant.Status.IPv6Prefix = alloc.IPv6.String()

	return succeeded(fmt.Sprintf("allocated %s and %s", alloc.IPv4, alloc.IPv6))
}

// statusAllocation parses the prefixes recorded in a Tenant's status.
// Unparseable values are ignored: status is not the source of truth.
func statusAllocation(t *tenancyv1alpha1.Tenant) ipam.Allocation {
	var a ipam.Allocation

	if p, err := netip.ParsePrefix(t.Status.IPv4Prefix); err == nil {
		a.IPv4 = p
	}

	if p, err := netip.ParsePrefix(t.Status.IPv6Prefix); err == nil {
		a.IPv6 = p
	}

	return a
}
