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
	// ConditionInstanceReady reports the tenant's headscale workload
	// (ConfigMap, PVC, Deployment, Service, allow NetworkPolicies) and that
	// the Deployment is available.
	ConditionInstanceReady = "InstanceReady"
	// ConditionAdminKeyReady reports that Secret headscale-admin holds an
	// API key the instance accepts.
	ConditionAdminKeyReady = "AdminKeyReady"
	// ConditionPreAuthKeyReady reports that the tenant user exists and
	// Secret tenant-preauth holds a pre-auth key the instance knows.
	ConditionPreAuthKeyReady = "PreAuthKeyReady"
	// ConditionRouteReady reports that HTTPRoute headscale in the tenant
	// namespace routes <name>.<base-domain> to the tenant Service and that
	// the shared Gateway has accepted it with all references resolved.
	ConditionRouteReady = "RouteReady"
	// ConditionDeleting is set when deletion has been requested. Its reasons
	// are GracePeriod (quiesced, data kept until status.purgeAfter), Purging
	// and PurgeFailed.
	ConditionDeleting = "Deleting"
	// ConditionSuspended reports whether the tenant is suspended
	// (spec.suspend). While it is True, Ready is False with reason
	// Suspended.
	ConditionSuspended = "Suspended"
	// ConditionSignInReady reports whether people can join with their own
	// account (spec.signIn). It is present only while spec.signIn is set and
	// never affects Ready: the shared relay denies a tenant that is not
	// Ready, and a sign-in problem must not disconnect joined devices.
	ConditionSignInReady = "SignInReady"
	// ConditionAccessRulesReady reports whether the instance enforces
	// spec.access. It is present while spec.access or spec.signIn is set
	// and, like SignInReady, never affects Ready.
	ConditionAccessRulesReady = "AccessRulesReady"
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
	// ReasonRBACConflict means RoleBinding controlplane-operator in the
	// tenant namespace exists with a different roleRef. roleRef is
	// immutable and the operator does not replace it; an administrator must
	// delete the binding (security review 6.4, B1).
	ReasonRBACConflict = "RBACConflict"
)

// Reasons reported on SignInReady. Messages never contain the client secret.
const (
	// ReasonSignInNotConfigured means spec.signIn names no issuer and the
	// operator has no --default-sign-in-issuer.
	ReasonSignInNotConfigured = "SignInNotConfigured"
	// ReasonSignInSecretMissing means Secret headscale-oidc or the key
	// spec.signIn.clientSecretKey names does not exist or is empty.
	ReasonSignInSecretMissing = "SignInSecretMissing"
	// ReasonSignInServiceUnavailable means the sign-in service did not
	// answer. It is retried.
	ReasonSignInServiceUnavailable = "SignInServiceUnavailable"
	// ReasonSignInServiceRefused means the sign-in service answered but
	// cannot be used, or its address is not allowed.
	ReasonSignInServiceRefused = "SignInServiceRefused"
	// ReasonSignInStarting means the settings are accepted and the instance
	// has not loaded them yet.
	ReasonSignInStarting = "SignInStarting"
)

// Reasons reported on AccessRulesReady.
const (
	// ReasonAccessUnrestricted means people can join by signing in while
	// spec.access is absent, so every device reaches every other.
	ReasonAccessUnrestricted = "AccessUnrestricted"
	// ReasonAccessRulesRefused means the instance did not accept the rules;
	// the previous ones stay in force. It is retried.
	ReasonAccessRulesRefused = "AccessRulesRefused"
	// ReasonTenantUserAmbiguous means another account uses the tenant's
	// name, so shares of the tenant's own devices are not in force.
	ReasonTenantUserAmbiguous = "TenantUserAmbiguous"
)

// Lifecycle reasons: deletion (on Deleting), suspension (on Ready and
// Suspended) and per-tenant upgrade (on InstanceReady).
const (
	// ReasonGracePeriod means the deleted tenant is quiesced and its data is
	// kept until status.purgeAfter.
	ReasonGracePeriod = "GracePeriod"
	// ReasonPurging means the grace period has ended and the tenant's
	// database, namespace and address prefixes are being released.
	ReasonPurging = "Purging"
	// ReasonPurgeFailed means a purge step failed; it is retried and the
	// finalizer stays until every step has completed.
	ReasonPurgeFailed = "PurgeFailed"
	// ReasonSuspended means spec.suspend is true: the instance is scaled to
	// zero, /verify denies the tenant's nodes, and all data and the route are
	// kept.
	ReasonSuspended = "Suspended"
	// ReasonResumed is the Suspended=False reason after spec.suspend is
	// cleared on a Tenant that had been suspended.
	ReasonResumed = "Resumed"
	// ReasonUpgrading means the instance Deployment is rolling out a new
	// headscale image; status.headscaleImage keeps the previous image until
	// the rollout completes.
	ReasonUpgrading = "Upgrading"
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

// Reasons reported on InstanceReady, AdminKeyReady and PreAuthKeyReady.
// Messages never contain key values or command output.
//
//nolint:gosec // G101: condition reasons, not credentials.
const (
	// ReasonConfigInvalid means the headscale configuration could not be
	// rendered (for example an unsafe server_url) or the operator's
	// instance settings are invalid; retrying cannot help.
	ReasonConfigInvalid = "ConfigInvalid"
	// ReasonInstanceProgressing means the Deployment is not available yet.
	ReasonInstanceProgressing = "InstanceProgressing"
	// ReasonInstanceUnreachable means the instance's /api/v1 could not be
	// reached or answered with an error other than 401.
	ReasonInstanceUnreachable = "InstanceUnreachable"
	// ReasonAdminKeyBootstrapFailed means `headscale apikeys create` could
	// not be run in the tenant pod or its output was not a key.
	ReasonAdminKeyBootstrapFailed = "AdminKeyBootstrapFailed"
	// ReasonAdminKeyExpirePending means a replaced admin API key could not
	// be expired on the instance yet; its identifier is kept in annotation
	// tenancy.know-me.tools/admin-key-pending-expire of Secret
	// headscale-admin and expiry is retried (security review 6.4, M3).
	ReasonAdminKeyExpirePending = "AdminKeyExpirePending"
	// ReasonPreAuthKeyFailed means the instance refused to create the
	// tenant user or pre-auth key.
	ReasonPreAuthKeyFailed = "PreAuthKeyFailed"
)

// Reasons reported on RouteReady.
const (
	// ReasonGatewayAPIUnavailable means the Gateway API CRDs (HTTPRoute
	// gateway.networking.k8s.io/v1) are not installed. Install them (the
	// Envoy Gateway Helm chart ships them) and the stage retries.
	ReasonGatewayAPIUnavailable = "GatewayAPIUnavailable"
	// ReasonRouteProgressing means the route exists but the Gateway has not
	// reported on it yet (no Gateway controller, or not processed yet).
	ReasonRouteProgressing = "RouteProgressing"
	// ReasonRouteNotAccepted means the Gateway reported Accepted=False or
	// ResolvedRefs=False for the route; the message carries its reason.
	ReasonRouteNotAccepted = "RouteNotAccepted"
)

// DeletionGuardFinalizer holds every Tenant until its resources are released:
// on deletion the operator quiesces the tenant, waits out the grace period,
// purges its database, role, namespace and prefixes, and only then removes it.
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

// AnnotationTenantUID carries the owning Tenant's metadata.uid on the tenant
// namespace and on the Secrets the operator writes into it. The operator
// adopts a pre-existing namespace, and reuses a stored database password,
// only when this annotation matches the Tenant's UID, so an object planted
// before the Tenant existed (or left by a deleted Tenant of the same name)
// is never trusted (security review 6.4, H1 and N7). Admission policy
// tenant-namespace-identity lets only the operator set or change it on a
// namespace.
const AnnotationTenantUID = "tenancy.know-me.tools/tenant-uid"

// AnnotationPurgeAfter carries, on a deleted Tenant, the RFC 3339 time after
// which its resources are purged. The operator writes it on every deletion
// reconcile, with D the deletion timestamp and G --deletion-grace-period:
//
//   - At the first quiesce (status.purgeAfter not yet set) any value already
//     present is ignored, and it becomes max(D + G, first quiesce + G).
//   - After that it is max(D + G, status.purgeAfter, its own current value):
//     setting it later extends the grace period, and the extension is kept;
//     setting it earlier, or to a value that does not parse, is overwritten.
//
// The grace period is therefore never shortened, by an edit or by an
// operator restart; a longer --deletion-grace-period extends one in flight.
// The value is rounded up to whole seconds. status.purgeAfter records the
// same time.
const AnnotationPurgeAfter = "tenancy.know-me.tools/purge-after"

// TenantSpec is the desired state of a Tenant.
//
// The tenant name (metadata.name) is the tenant's identity: every derived
// identifier (namespace, database, hostname, MagicDNS domain) is computed
// from it. Every spec field is optional, so an empty spec is valid.
type TenantSpec struct {
	// Suspend scales the tenant's headscale instance to zero and makes the
	// shared relay deny its nodes, keeping its data and route. Ignored once
	// the Tenant is being deleted. Absent and false are the same.
	// +kubebuilder:default=false
	// +optional
	Suspend bool `json:"suspend,omitempty"`

	// HeadscaleImage overrides the operator's --headscale-image for this
	// tenant. It must be pinned by digest: <repo>[:tag]@sha256:<64 lowercase
	// hex>. Whether the image exists is not checked at admission. Empty
	// means the operator default.
	// +kubebuilder:validation:MaxLength=512
	// +kubebuilder:validation:XValidation:rule=`self.matches('^[^@\\s]+(:[^@\\s/]+)?@sha256:[a-f0-9]{64}$')`,message="headscaleImage must be pinned by digest: <repo>[:tag]@sha256:<64 lowercase hex>"
	// +optional
	HeadscaleImage string `json:"headscaleImage,omitempty"`

	// SignIn lets people join devices with an account of an OpenID Connect
	// service such as Ory. Absent means devices join only with a key or by
	// an administrator's command, which keep working either way.
	// +optional
	SignIn *SignInSpec `json:"signIn,omitempty"`

	// Access limits which devices reach each other. Absent means every
	// device in the tenant reaches every other. Present, even empty, means
	// each person reaches only their own devices, plus what is listed here.
	// +optional
	Access *AccessSpec `json:"access,omitempty"`
}

// AccessSpec lists who reaches more than their own devices. People are named
// by verified email address, spelled as the sign-in service reports it, and
// count once they have joined by signing in. Devices joined with a key or an
// administrator's command belong to the tenant itself, not to a person.
type AccessSpec struct {
	// Administrators reach every device in the tenant.
	// +kubebuilder:validation:MaxItems=50
	// +kubebuilder:validation:items:MaxLength=254
	// +kubebuilder:validation:items:Pattern=`^[^@\s]+@[^@\s]+$`
	// +listType=set
	// +optional
	Administrators []string `json:"administrators,omitempty"`

	// Shares let people reach devices that are not theirs.
	// +kubebuilder:validation:MaxItems=50
	// +listType=atomic
	// +optional
	Shares []AccessShare `json:"shares,omitempty"`
}

// AccessShare lets every person in People reach the named devices, on every
// port. It does not work in the other direction.
//
// +kubebuilder:validation:XValidation:rule="(has(self.devicesOf) && size(self.devicesOf) > 0) || (has(self.tenantDevices) && self.tenantDevices)",message="a share needs devicesOf or tenantDevices"
type AccessShare struct {
	// People who get access.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=50
	// +kubebuilder:validation:items:MaxLength=254
	// +kubebuilder:validation:items:Pattern=`^[^@\s]+@[^@\s]+$`
	// +listType=set
	People []string `json:"people"`

	// DevicesOf are the people whose devices are shared.
	// +kubebuilder:validation:MaxItems=50
	// +kubebuilder:validation:items:MaxLength=254
	// +kubebuilder:validation:items:Pattern=`^[^@\s]+@[^@\s]+$`
	// +listType=set
	// +optional
	DevicesOf []string `json:"devicesOf,omitempty"`

	// TenantDevices shares the devices joined with a key or an
	// administrator's command.
	// +optional
	TenantDevices bool `json:"tenantDevices,omitempty"`
}

// SignInSpec selects the sign-in service of a tenant and who may join.
//
// Exactly one list must be filled. headscale treats empty lists as
// "everyone", and it requires a person to match both lists when both are
// set, which is not what naming people and a domain suggests.
//
// +kubebuilder:validation:XValidation:rule="(has(self.allowedEmails) && size(self.allowedEmails) > 0) || (has(self.allowedDomains) && size(self.allowedDomains) > 0)",message="signIn needs allowedEmails or allowedDomains: without one, everyone with an account could join"
// +kubebuilder:validation:XValidation:rule="!(has(self.allowedEmails) && size(self.allowedEmails) > 0 && has(self.allowedDomains) && size(self.allowedDomains) > 0)",message="signIn takes allowedEmails or allowedDomains, not both: with both, a person would have to match both"
type SignInSpec struct {
	// Issuer is the https address of the service, exactly as the service
	// reports it. Empty means the operator's --default-sign-in-issuer. A
	// changed service is used only after the operator has checked it; until
	// then the previous one stays active.
	// +kubebuilder:validation:MaxLength=512
	// +kubebuilder:validation:Pattern=`^https://[^\s?#@]+$`
	// +optional
	Issuer string `json:"issuer,omitempty"`

	// ClientID identifies this tenant at the service. Register one client
	// per tenant.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	ClientID string `json:"clientID"`

	// ClientSecretKey is the key in Secret headscale-oidc, in the tenant
	// namespace, that holds the client secret. The secret itself is never
	// part of a Tenant. To change service, add the new secret under another
	// key first, so the active one keeps working.
	// +kubebuilder:default=client_secret
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9][-A-Za-z0-9_.]*$`
	// +optional
	ClientSecretKey string `json:"clientSecretKey,omitempty"`

	// AllowedEmails are the people who may join, by email address exactly as
	// the service reports it. Only verified addresses count.
	// +kubebuilder:validation:MaxItems=500
	// +kubebuilder:validation:items:MaxLength=254
	// +kubebuilder:validation:items:Pattern=`^[^@\s]+@[^@\s]+$`
	// +listType=set
	// +optional
	AllowedEmails []string `json:"allowedEmails,omitempty"`

	// AllowedDomains admit everyone with a verified email address at one of
	// these domains.
	// +kubebuilder:validation:MaxItems=50
	// +kubebuilder:validation:items:MaxLength=253
	// +kubebuilder:validation:items:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)+$`
	// +listType=set
	// +optional
	AllowedDomains []string `json:"allowedDomains,omitempty"`
}

// SignInStatus is the sign-in setting the tenant's instance runs with. It
// differs from spec.signIn while a new service has not passed its check.
type SignInStatus struct {
	// Issuer is the active service.
	Issuer string `json:"issuer"`
	// ClientID is the active client.
	ClientID string `json:"clientID"`
	// ClientSecretKey is the key in Secret headscale-oidc in use.
	ClientSecretKey string `json:"clientSecretKey"`
	// AllowedEmails are the people the instance admits.
	// +optional
	AllowedEmails []string `json:"allowedEmails,omitempty"`
	// AllowedDomains are the email domains the instance admits.
	// +optional
	AllowedDomains []string `json:"allowedDomains,omitempty"`
	// RestartedAt is when the operator last restarted the instance because
	// it had started without reaching the service.
	// +optional
	RestartedAt *metav1.Time `json:"restartedAt,omitempty"`
	// Restarts counts those restarts since sign-in last worked.
	// +optional
	Restarts int32 `json:"restarts,omitempty"`
}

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

	// AdminKeySecret names the Secret in the tenant namespace holding the
	// instance's admin API key. Only the name is recorded, never the key.
	// +optional
	AdminKeySecret string `json:"adminKeySecret,omitempty"`

	// PreAuthKeySecret names the Secret in the tenant namespace holding the
	// tenant user's single-use pre-auth key. Only the name is recorded,
	// never the key.
	// +optional
	PreAuthKeySecret string `json:"preAuthKeySecret,omitempty"`

	// PurgeAfter is, for a deleted Tenant, the time after which its
	// resources are purged. It is written by the operator only, and holds
	// the same time as annotation tenancy.know-me.tools/purge-after (see
	// AnnotationPurgeAfter for how that time is computed; it never moves
	// earlier).
	// +optional
	PurgeAfter *metav1.Time `json:"purgeAfter,omitempty"`

	// HeadscaleImage is the image the tenant's instance has fully rolled
	// out. It changes only after a rollout completes.
	// +optional
	HeadscaleImage string `json:"headscaleImage,omitempty"`

	// SignIn is the active sign-in setting. Absent means sign-in is off.
	// +optional
	SignIn *SignInStatus `json:"signIn,omitempty"`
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

	// +kubebuilder:default={}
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
