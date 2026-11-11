package controller

import (
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
)

// DefaultDenyPolicyName is the name of the default-deny NetworkPolicy placed
// in every tenant namespace. Later changes add narrowly scoped allow
// policies next to it; they never edit this one.
const DefaultDenyPolicyName = "default-deny"

// tenantLabels are the labels on every object the operator creates for a
// tenant, including the tenant namespace.
func tenantLabels(tenant string) map[string]string {
	return map[string]string{
		tenancyv1alpha1.LabelTenant:    tenant,
		tenancyv1alpha1.LabelManagedBy: tenancyv1alpha1.ManagedByValue,
	}
}

// DefaultDenyNetworkPolicy returns the policy that denies all ingress and
// egress for every pod in the tenant namespace. The reference copy in
// deploy/base/tenant-templates is checked against this function by
// TestDefaultDenyTemplateMatchesReconciler.
func DefaultDenyNetworkPolicy(namespace, tenant string) *networkingv1.NetworkPolicy {
	return &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{
			Name:      DefaultDenyPolicyName,
			Namespace: namespace,
			Labels:    tenantLabels(tenant),
		},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{},
			PolicyTypes: []networkingv1.PolicyType{
				networkingv1.PolicyTypeIngress,
				networkingv1.PolicyTypeEgress,
			},
		},
	}
}
