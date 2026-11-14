// Package v1alpha1 contains the v1alpha1 API of the tenancy.know-me.tools
// group: the cluster-scoped Tenant resource that represents one isolated
// headscale tailnet.
//
// +kubebuilder:object:generate=true
// +groupName=tenancy.know-me.tools
package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var (
	// GroupVersion is the group and version used to register these objects.
	GroupVersion = schema.GroupVersion{Group: "tenancy.know-me.tools", Version: "v1alpha1"}

	// SchemeBuilder adds the types of this package to a runtime.Scheme.
	SchemeBuilder = runtime.NewSchemeBuilder(addKnownTypes)

	// AddToScheme adds the types in this group-version to the given scheme.
	AddToScheme = SchemeBuilder.AddToScheme
)

// addKnownTypes registers Tenant and TenantList, and the meta types every
// group-version carries, as controller-runtime's deprecated scheme.Builder
// did.
func addKnownTypes(s *runtime.Scheme) error {
	s.AddKnownTypes(GroupVersion, &Tenant{}, &TenantList{})
	metav1.AddToGroupVersion(s, GroupVersion)

	return nil
}
