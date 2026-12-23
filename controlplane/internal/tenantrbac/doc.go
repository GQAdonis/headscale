// Package tenantrbac holds only controller-gen RBAC markers. `make
// manifests` renders them into ClusterRole controlplane-tenant-workload
// (deploy/base/rbac/tenant-workload/role.yaml).
//
// That ClusterRole is never bound cluster-wide. The Tenant reconciler binds
// it with RoleBinding controlplane-operator inside each tenant-<name>
// namespace it creates (internal/controller, ensureTenantRBAC), so every
// write the operator makes to tenant workload objects, Secrets and
// pods/exec is confined to tenant namespaces (security review 6.4, B1).
// Admission policy controlplane-operator-rolebinding-scope
// (deploy/base/admission) stops the operator from binding it anywhere else
// or to any other subject.
//
// create cannot be limited by object name in RBAC, so create is granted per
// resource; reads and updates are limited to the fixed object names the
// operator writes. HTTPRoute headscale may also be deleted: a deleted
// Tenant's route is removed when it is quiesced (release-tenant-resources
// decision 9). The Deployment is scaled to 0 with the existing patch.
// Secret headscale-oidc (the sign-in client secret) belongs to the
// administrator: the operator may only read it.
//
// +kubebuilder:rbac:groups="",resources=secrets,verbs=create
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;update;patch,resourceNames=headscale-admin;headscale-db;headscale-signin;tenant-preauth
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get,resourceNames=headscale-oidc
// +kubebuilder:rbac:groups="",resources=configmaps,verbs=create
// +kubebuilder:rbac:groups="",resources=configmaps,verbs=get;update;patch,resourceNames=headscale-config
// +kubebuilder:rbac:groups="",resources=services,verbs=create
// +kubebuilder:rbac:groups="",resources=services,verbs=get;update;patch,resourceNames=headscale
// +kubebuilder:rbac:groups="",resources=persistentvolumeclaims,verbs=create
// +kubebuilder:rbac:groups="",resources=persistentvolumeclaims,verbs=get;update;patch,resourceNames=headscale-data
// +kubebuilder:rbac:groups=apps,resources=deployments,verbs=create;update;patch
// +kubebuilder:rbac:groups=networking.k8s.io,resources=networkpolicies,verbs=create;update;patch
// +kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=httproutes,verbs=create;update;patch
// +kubebuilder:rbac:groups=gateway.networking.k8s.io,resources=httproutes,verbs=delete,resourceNames=headscale
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list
// +kubebuilder:rbac:groups="",resources=pods/exec,verbs=create
package tenantrbac
