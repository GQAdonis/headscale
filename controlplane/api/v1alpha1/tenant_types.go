package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Condition types reported in TenantStatus.Conditions.
//
// Ready is True only when every stage condition listed by the operator for
// this release is True. Later changes add stages (database, instance, route)
// by adding condition types here and registering a stage in the reconciler.
const (
	// ConditionReady summarises all provisioning stages.
	ConditionReady = "Ready"
	// ConditionNamespaceReady reports the tenant namespace and its
	// default-deny NetworkPolicy.
	ConditionNamespaceReady = "NamespaceReady"
	// ConditionAddressesAllocated reports the IPv4 and IPv6 prefix allocation.
	ConditionAddressesAllocated = "AddressesAllocated"
	// ConditionDatabaseReady reports the tenant's Postgres role and database
	// and the headscale-db credential Secret in the tenant namespace.
	ConditionDatabaseReady = "DatabaseReady"
	// ConditionDeleting is set when deletion has been requested. It is always
	// False in this release, with reason DeletionNotSupported.
	ConditionDeleting = "Deleting"
)

// Condition reasons. Reasons are CamelCase machine-readable values.
const (
	ReasonSucceeded            = "Succeeded"
	ReasonPending              = "Pending"
	ReasonStageFailed          = "StageFailed"
	ReasonInvalidName          = "InvalidName"
	ReasonNamespaceConflict    = "NamespaceConflict"
	ReasonNamespaceTerminating = "NamespaceTerminating"
	ReasonPoolExhausted        = "PoolExhausted"
	ReasonAllocationFailed     = "AllocationFailed"
	ReasonAPIError             = "APIError"
	ReasonDeletionNotSupported = "DeletionNotSupported"
)

// Reasons reported on the DatabaseReady condition.
//
//nolint:gosec // G101: condition reasons, not credentials.
const (
	// ReasonAdminSecretNotConfigured means the operator was started without
	// a Postgres admin Secret reference.
	ReasonAdminSecretNotConfigured = "AdminSecretNotConfigured"
	// ReasonAdminSecretMissing means the configured admin Secret does not
	// exist.
	ReasonAdminSecretMissing = "AdminSecretMissing"
	// ReasonAdminSecretInvalid means the admin Secret lacks required keys or
	// holds malformed values.
	ReasonAdminSecretInvalid = "AdminSecretInvalid"
	// ReasonDatabaseUnavailable means provisioning against Postgres failed,
	// for example because the server is unreachable. It is retried with
	// backoff.
	ReasonDatabaseUnavailable = "DatabaseUnavailable"
	// ReasonDatabaseRefused means the provisioner refused its input
	// (identifier or password); retrying cannot help.
	ReasonDatabaseRefused = "DatabaseRefused"
)

// DeletionGuardFinalizer holds every Tenant: deletion is unsupported in this
// release, so the operator never removes it.
const DeletionGuardFinalizer = "tenancy.know-me.tools/deletion-guard"

// Labels the operator puts on objects it creates for a tenant.
const (
	// LabelTenant carries the tenant name on every per-tenant object,
	// including the tenant namespace itself.
	LabelTenant = "tenancy.know-me.tools/tenant"
	// LabelManagedBy is the standard managed-by label.
	LabelManagedBy = "app.kubernetes.io/managed-by"
	// ManagedByValue is the LabelManagedBy value used by this operator.
	ManagedByValue = "headscale-controlplane"
)

// TenantSpec is the desired state of a Tenant.
//
// The tenant name (metadata.name) is the tenant's identity: every derived
// identifier (namespace, database, hostname, MagicDNS domain) is computed
// from it. The spec has no fields yet; later changes add optional fields
// without breaking existing objects.
type TenantSpec struct{}

// TenantStatus is the observed state of a Tenant.
type TenantStatus struct {
	// ObservedGeneration is the metadata.generation the status reflects.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Conditions holds Ready plus one condition per provisioning stage.
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// Namespace is the tenant namespace, tenant-<name>.
	// +optional
	Namespace string `json:"namespace,omitempty"`

	// DatabaseName is the Postgres database and role identifier,
	// hs_<name> with hyphens mapped to underscores.
	// +optional
	DatabaseName string `json:"databaseName,omitempty"`

	// Hostname is the public headscale hostname, <name>.know-me.tools.
	// +optional
	Hostname string `json:"hostname,omitempty"`

	// MagicDNSBaseDomain is the tailnet MagicDNS base domain,
	// <name>.ts.know-me.tools.
	// +optional
	MagicDNSBaseDomain string `json:"magicDNSBaseDomain,omitempty"`

	// IPv4Prefix is the tenant's IPv4 /22 inside 100.64.0.0/10.
	// Empty until allocated.
	// +optional
	IPv4Prefix string `json:"ipv4Prefix,omitempty"`

	// IPv6Prefix is the tenant's IPv6 /64 inside fd7a:115c:a1e0::/48.
	// Empty until allocated.
	// +optional
	IPv6Prefix string `json:"ipv6Prefix,omitempty"`
}

// Tenant is one isolated headscale tailnet served by its own headscale
// instance. Tenants are cluster-scoped; the name must be a lowercase DNS
// label of at most 40 characters and must not be a reserved hostname.
//
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=tnt,categories=headscale
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Reason",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].reason`
// +kubebuilder:printcolumn:name="Hostname",type=string,JSONPath=`.status.hostname`
// +kubebuilder:printcolumn:name="IPv4",type=string,JSONPath=`.status.ipv4Prefix`
// +kubebuilder:printcolumn:name="IPv6",type=string,JSONPath=`.status.ipv6Prefix`,priority=1
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:validation:XValidation:rule="self.metadata.name.size() <= 40",message="tenant name must be at most 40 characters"
// +kubebuilder:validation:XValidation:rule="self.metadata.name.matches('^[a-z0-9]([-a-z0-9]*[a-z0-9])?$')",message="tenant name must be a lowercase RFC 1123 DNS label"
// +kubebuilder:validation:XValidation:rule="!(self.metadata.name in ['derp', 'api', 'ts', 'www', 'auth', 'admin', 'controlplane'])",message="tenant name is reserved (derp, api, ts, www, auth, admin, controlplane)"
type Tenant struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// +optional
	Spec TenantSpec `json:"spec,omitempty"`
	// +optional
	Status TenantStatus `json:"status,omitempty"`
}

// TenantList is a list of Tenants.
//
// +kubebuilder:object:root=true
type TenantList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Tenant `json:"items"`
}

func init() {
	SchemeBuilder.Register(&Tenant{}, &TenantList{})
}
