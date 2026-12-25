// Package controller holds the Tenant reconciler.
package controller

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/ipam"
	"github.com/juanfont/headscale/controlplane/internal/naming"
	"github.com/juanfont/headscale/controlplane/internal/workload"
)

// Requeue intervals for conditions that only an operator action resolves.
const (
	permanentFailureRequeue = 5 * time.Minute
	namespaceBusyRequeue    = 10 * time.Second
)

// ReconcileTimeout bounds the provisioning stages of one reconcile
// (security review 6.4, N1): a hanging tenant instance or Postgres cannot
// pin one of the few reconcile workers. Status is still written afterwards.
const ReconcileTimeout = 2 * time.Minute

// statusWriteTimeout bounds the status patch after the stages.
const statusWriteTimeout = 10 * time.Second

// TenantReconciler provisions the per-tenant resources this release
// defines: the tenant namespace with its default-deny NetworkPolicy, the
// tenant's address prefixes, its Postgres role, database and headscale-db
// credential Secret, its headscale instance (workload, admin API key,
// tenant user and pre-auth key) and its HTTPRoute on the shared Gateway. It records the derived identifiers and
// Secret names (never values) in status.
//
// The reconciler never sets owner references on tenant resources: the
// Tenant is held by a finalizer that the operator removes only after the
// grace period and the ordered purge (delete.go), and an owner reference
// would let garbage collection destroy tenant data before that, or if the
// finalizer were removed by hand.
type TenantReconciler struct {
	client.Client
	// APIReader reads uncached. It is used where a stale or label-filtered
	// cache would give a wrong answer: namespaces and NetworkPolicies the
	// operator may not have created.
	APIReader client.Reader
	// Allocator hands out tenant prefixes.
	Allocator *ipam.Allocator
	// Releaser releases a purged tenant's prefixes into quarantine; nil
	// means Allocator. Tests substitute fakes.
	Releaser PrefixReleaser
	// AdminSecret names the operator-supplied Secret holding the Postgres
	// admin connection settings (decision 3a). Credentials are only ever
	// read from it, never from flags, manifests or the Tenant.
	AdminSecret types.NamespacedName
	// NewProvisioner builds the database provisioner from the admin
	// settings; nil means NewPostgresProvisioner. Tests substitute a fake.
	NewProvisioner ProvisionerFactory
	// MaxConcurrentReconciles bounds parallel reconciles. Allocation is safe
	// under concurrency because the ledger uses optimistic concurrency.
	MaxConcurrentReconciles int

	// Instance holds the tenant instance settings (image, base domain,
	// network peers, DERP region, key lifetimes).
	Instance InstanceConfig
	// Executor runs `headscale apikeys create` in tenant pods (decision 1a).
	Executor PodExecutor
	// RouteGateway is the shared Gateway listener tenant HTTPRoutes attach
	// to; zero means workload.DefaultGatewayRef().
	RouteGateway workload.GatewayRef
	// GatewayControllerName is the controllerName whose HTTPRoute parent
	// status counts as acceptance; empty means DefaultGatewayControllerName.
	GatewayControllerName string
	// WatchRoutes registers a watch on HTTPRoutes at setup. cmd/operator
	// sets it when the Gateway API CRDs are installed at start; without them
	// the watch would stop the manager from starting. Otherwise the route
	// stage re-discovers the API on each reconcile that finds it absent,
	// starts the watch once it is served, and reports GatewayAPIUnavailable
	// until then (D-02).
	WatchRoutes bool
	// DisableGatewayAPIRediscovery is a test hook (scenario DB-2's negative
	// control): when set, a Gateway API missing at setup is never looked
	// for again and RouteReady stays GatewayAPIUnavailable.
	DisableGatewayAPIRediscovery bool
	// GatewayAPIRecheck is the requeue while the Gateway API is absent; 0
	// means DefaultGatewayAPIRecheck.
	GatewayAPIRecheck time.Duration
	// InstanceURL maps a tenant namespace to its /api/v1 base URL; nil means
	// http://headscale.<namespace>.svc:8080. Tests point it at a fake.
	InstanceURL func(namespace string) string
	// HTTPClient calls tenant instances; nil means
	// headscaleapi.NewHTTPClient(). Either way responses are capped and
	// redirects refused.
	HTTPClient *http.Client
	// SignIn checks sign-in services; nil means signin.NewChecker().
	SignIn SignInChecker
	// Clock returns the current time; nil means time.Now.
	Clock func() time.Time

	// OperatorServiceAccount is the subject of the per-tenant RoleBinding
	// (ensureTenantRBAC); zero fields default to
	// controlplane-system/controlplane-operator.
	OperatorServiceAccount types.NamespacedName
	// TenantDBConnectionLimit is the CONNECTION LIMIT of tenant Postgres
	// roles; headscale's pool is rendered one below it. 0 means
	// pgprovision.DefaultConnectionLimit.
	TenantDBConnectionLimit int
	// ExecTimeout bounds `headscale apikeys create`; 0 means
	// DefaultExecTimeout.
	ExecTimeout time.Duration

	// Lifecycle holds the operator-wide deletion settings
	// (--deletion-grace-period, --prefix-quarantine). reconcileDelete
	// (delete.go) holds a deleted Tenant for DeletionGracePeriod; a zero
	// value means DefaultDeletionGracePeriod.
	Lifecycle LifecycleConfig

	// routeWatch is the deferred HTTPRoute watch, set by SetupWithManager
	// when WatchRoutes is false.
	routeWatch *routeWatch
}

// Lifecycle defaults, matching the operator flags.
const (
	// DefaultDeletionGracePeriod is how long a deleted Tenant is kept
	// quiesced before its resources are purged.
	DefaultDeletionGracePeriod = 168 * time.Hour
	// DefaultPrefixQuarantine is how long a released address prefix stays
	// unavailable for reallocation (ipam.DefaultQuarantine).
	DefaultPrefixQuarantine = ipam.DefaultQuarantine
)

// LifecycleConfig holds the operator-wide tenant lifecycle settings.
// cmd/operator validates them before the manager starts.
type LifecycleConfig struct {
	// DeletionGracePeriod is how long a deleted Tenant is kept quiesced
	// before it is purged; it is always greater than zero.
	DeletionGracePeriod time.Duration
	// PrefixQuarantine is how long a released prefix stays unavailable for
	// reallocation; 0 means released prefixes are reusable at once. The
	// allocator enforces it (ipam.WithQuarantine); it is recorded here for
	// status messages.
	PrefixQuarantine time.Duration
}

// stageResult is the outcome of one provisioning stage.
type stageResult struct {
	ok      bool
	reason  string
	message string
	// requeueAfter asks for a later retry of a condition that is not an
	// error (for example pool exhaustion).
	requeueAfter time.Duration
	// err is a transient error; it is returned to controller-runtime so the
	// request is retried with backoff.
	err error
	// suspended marks a not-ok result that is not a failure: the instance
	// stage of a suspended tenant (suspend.go). The condition is False with
	// the result's reason and the later stages still run.
	suspended bool
}

func succeeded(message string) stageResult {
	return stageResult{ok: true, reason: tenancyv1alpha1.ReasonSucceeded, message: message}
}

// stage is one provisioning step that owns one condition type. Later
// changes (database, instance, route) append stages; Ready is True only
// when every stage succeeded.
type stage struct {
	condition string
	run       func(ctx context.Context, tenant *tenancyv1alpha1.Tenant) stageResult
	// needsInstance marks a stage that calls the running instance; it is
	// skipped while the tenant is suspended (suspend.go).
	needsInstance bool
}

func (r *TenantReconciler) stages() []stage {
	return []stage{
		{condition: tenancyv1alpha1.ConditionNamespaceReady, run: r.ensureNamespace},
		{condition: tenancyv1alpha1.ConditionAddressesAllocated, run: r.ensureAddresses},
		{condition: tenancyv1alpha1.ConditionDatabaseReady, run: r.ensureDatabase},
		{condition: tenancyv1alpha1.ConditionInstanceReady, run: r.ensureInstance},
		{condition: tenancyv1alpha1.ConditionRouteReady, run: r.ensureRoute},
		{condition: tenancyv1alpha1.ConditionAdminKeyReady, run: r.ensureAdminKey, needsInstance: true},
		{condition: tenancyv1alpha1.ConditionPreAuthKeyReady, run: r.ensurePreAuthKey, needsInstance: true},
	}
}

// RBAC for the Tenant reconciler (security review 6.4, B1).
//
// This ClusterRole (controlplane-operator, bound cluster-wide) holds no
// write access to any namespaced workload object, Secret or pods/exec. It
// can:
//   - manage Tenants;
//   - read, create, patch and delete namespaces (fenced by admission
//     policy tenant-namespace-identity: only tenant-<name> namespaces can
//     carry a tenant label or tenant-uid annotation, only the operator can
//     set them, and the operator may delete only a tenant-<name> namespace
//     carrying label <name> and a tenant-uid annotation, release decision 8,
//     SEC-9);
//   - read (get/list/watch) NetworkPolicies, Deployments and HTTPRoutes,
//     which it watches across namespaces;
//   - create RoleBindings, and read/update only RoleBindings named
//     controlplane-operator, binding only ClusterRole
//     controlplane-tenant-workload (bind with resourceNames); admission
//     policy controlplane-operator-rolebinding-scope further pins every
//     binding it writes to a tenant namespace, that ClusterRole and its own
//     ServiceAccount.
//
// Everything it writes inside a tenant namespace (Secrets, ConfigMap, PVC,
// Service, Deployment, NetworkPolicies, HTTPRoute, pods/exec for decision
// 1a's `headscale apikeys create`) comes from ClusterRole
// controlplane-tenant-workload (markers in internal/tenantrbac), which
// ensureTenantRBAC binds inside each tenant-<name> namespace it creates.
// pods/exec is therefore possible only in tenant namespaces, against the
// pod selected by the tenant's labels.
//
// In its own namespace (Role, controlplane-system) it reads only Secret
// postgres-admin and reads/updates only ConfigMap tenant-address-ledger.
// Renaming --postgres-admin-secret or --ledger-configmap, or installing
// into another namespace, needs a matching RBAC overlay.
//
// +kubebuilder:rbac:groups=tenancy.know-me.tools,resources=tenants,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=tenancy.know-me.tools,resources=tenants/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=tenancy.know-me.tools,resources=tenants/finalizers,verbs=update
// +kubebuilder:rbac:groups="",resources=namespaces,verbs=get;list;watch;create;patch;delete
// +kubebuilder:rbac:groups=networking.k8s.io,resources=networkpolicies,verbs=get;list;watch
// +kubebuilder:rbac:groups=apps,resources=deployments,verbs=get;list;watch
// +kubebuilder:rbac:groups=rbac.authorization.k8s.io,resources=rolebindings,verbs=create
// +kubebuilder:rbac:groups=rbac.authorization.k8s.io,resources=rolebindings,verbs=get;update;patch,resourceNames=controlplane-operator
// +kubebuilder:rbac:groups=rbac.authorization.k8s.io,resources=clusterroles,verbs=bind,resourceNames=controlplane-tenant-workload
// +kubebuilder:rbac:groups="",namespace=controlplane-system,resources=secrets,verbs=get,resourceNames=postgres-admin
// +kubebuilder:rbac:groups="",namespace=controlplane-system,resources=configmaps,verbs=create
// +kubebuilder:rbac:groups="",namespace=controlplane-system,resources=configmaps,verbs=get;update,resourceNames=tenant-address-ledger
// +kubebuilder:rbac:groups=coordination.k8s.io,namespace=controlplane-system,resources=leases,verbs=get;create;update
// +kubebuilder:rbac:groups="",namespace=controlplane-system,resources=events,verbs=create;patch

// Reconcile converges one Tenant.
func (r *TenantReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	tenant := &tenancyv1alpha1.Tenant{}
	if err := r.Get(ctx, req.NamespacedName, tenant); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	if !tenant.DeletionTimestamp.IsZero() {
		return r.reconcileDelete(ctx, tenant)
	}

	// The finalizer goes on before any side effect, so a Tenant can never
	// own resources without being held.
	if controllerutil.AddFinalizer(tenant, tenancyv1alpha1.DeletionGuardFinalizer) {
		if err := r.Update(ctx, tenant); err != nil {
			return ctrl.Result{}, fmt.Errorf("add deletion guard finalizer: %w", err)
		}
	}

	before := tenant.DeepCopy()
	tenant.Status.ObservedGeneration = tenant.Generation

	if err := naming.Validate(tenant.Name); err != nil {
		// Admission (CEL) normally rejects these names; refuse to act if
		// one slipped through rather than create resources for it.
		r.setCondition(tenant, tenancyv1alpha1.ConditionReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonInvalidName, err.Error())

		return ctrl.Result{}, r.patchStatus(ctx, before, tenant)
	}

	ids := r.identifiers(tenant.Name)
	tenant.Status.Namespace = ids.Namespace
	tenant.Status.DatabaseName = ids.DatabaseName
	tenant.Status.Hostname = ids.Hostname
	tenant.Status.MagicDNSBaseDomain = ids.MagicDNSBaseDomain

	stageCtx, cancel := context.WithTimeout(ctx, ReconcileTimeout)
	result, stageErr := r.runStages(stageCtx, tenant)

	cancel()

	// The status write gets its own bound: the stage deadline may have
	// expired, and the conditions must still be recorded.
	statusCtx, cancelStatus := context.WithTimeout(context.WithoutCancel(ctx), statusWriteTimeout)
	defer cancelStatus()

	if err := r.patchStatus(statusCtx, before, tenant); err != nil {
		return ctrl.Result{}, err
	}

	if stageErr == nil && result.RequeueAfter == 0 {
		result.RequeueAfter = recheckAfter(tenant)
	}

	return result, stageErr
}

// runStages runs every stage in order. After the first failing stage the
// remaining stages are reported as Pending, and Ready is False naming the
// failed stage. While the tenant is suspended the stages that need a
// running instance are skipped, and Ready is False/Suspended unless a stage
// failed (suspend.go).
func (r *TenantReconciler) runStages(ctx context.Context, tenant *tenancyv1alpha1.Tenant) (ctrl.Result, error) {
	var (
		failed     *stage
		res        stageResult
		scaledDown bool
	)

	suspended := isSuspended(tenant)
	r.reportSuspension(tenant, suspended)

	for _, s := range r.stages() {
		if failed != nil {
			r.setCondition(tenant, s.condition, metav1.ConditionUnknown, tenancyv1alpha1.ReasonPending,
				"waiting for "+failed.condition)

			// Sign-in is settled by the instance stage, which did not run.
			if s.condition == tenancyv1alpha1.ConditionInstanceReady && tenant.Spec.SignIn != nil {
				r.setCondition(tenant, tenancyv1alpha1.ConditionSignInReady, metav1.ConditionUnknown, tenancyv1alpha1.ReasonPending,
					"waiting for "+failed.condition)
			}

			continue
		}

		if suspended && s.needsInstance {
			r.skipWhileSuspended(tenant, s.condition)

			continue
		}

		res = s.run(ctx, tenant)

		switch {
		case res.ok:
			r.setCondition(tenant, s.condition, metav1.ConditionTrue, res.reason, res.message)
		case res.suspended:
			r.setCondition(tenant, s.condition, metav1.ConditionFalse, res.reason, res.message)
			scaledDown = true
		default:
			r.setCondition(tenant, s.condition, metav1.ConditionFalse, res.reason, res.message)
			failed = &s
		}
	}

	r.reportAccess(ctx, tenant, failed)

	if suspended && !scaledDown {
		// An earlier stage failed before the instance stage rendered 0
		// replicas; suspend must still stop the instance.
		if err := r.scaleDownSuspended(ctx, tenant); err != nil {
			res.err = errors.Join(res.err, err)
		}
	}

	if suspended {
		// Ready is False/Suspended while suspended, whatever else failed;
		// a failed stage keeps its own condition and is retried.
		msg := "spec.suspend is true: the instance is scaled to 0; clear it to resume"
		if failed != nil {
			msg += fmt.Sprintf("; %s is False (%s): %s", failed.condition, res.reason, res.message)
		}

		r.setCondition(tenant, tenancyv1alpha1.ConditionReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonSuspended, msg)

		if failed == nil || res.err != nil {
			return ctrl.Result{}, res.err
		}

		return ctrl.Result{RequeueAfter: res.requeueAfter}, nil
	}

	if failed == nil {
		r.setCondition(tenant, tenancyv1alpha1.ConditionReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded,
			"all provisioning stages succeeded")

		return ctrl.Result{}, nil
	}

	r.setCondition(tenant, tenancyv1alpha1.ConditionReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonStageFailed,
		fmt.Sprintf("%s is False (%s): %s", failed.condition, res.reason, res.message))

	if res.err != nil {
		return ctrl.Result{}, res.err
	}

	return ctrl.Result{RequeueAfter: res.requeueAfter}, nil
}

func (r *TenantReconciler) setCondition(tenant *tenancyv1alpha1.Tenant, condType string, status metav1.ConditionStatus, reason, message string) {
	meta.SetStatusCondition(&tenant.Status.Conditions, metav1.Condition{
		Type:               condType,
		Status:             status,
		Reason:             reason,
		Message:            message,
		ObservedGeneration: tenant.Generation,
	})
}

// patchStatus writes status with a merge patch, skipping no-op writes so a
// converged Tenant does not trigger an endless reconcile loop.
func (r *TenantReconciler) patchStatus(ctx context.Context, before, after *tenancyv1alpha1.Tenant) error {
	if equality.Semantic.DeepEqual(before.Status, after.Status) {
		return nil
	}

	if err := r.Status().Patch(ctx, after, client.MergeFrom(before)); err != nil {
		return fmt.Errorf("patch tenant status: %w", err)
	}

	return nil
}

// SetupWithManager registers the reconciler. Namespaces, NetworkPolicies,
// Deployments and (when WatchRoutes) HTTPRoutes are mapped back to their
// Tenant through the tenant label, because the operator deliberately sets
// no owner references.
func (r *TenantReconciler) SetupWithManager(mgr ctrl.Manager) error {
	b := ctrl.NewControllerManagedBy(mgr).
		For(&tenancyv1alpha1.Tenant{}).
		Watches(&corev1.Namespace{}, handler.EnqueueRequestsFromMapFunc(tenantForObject)).
		Watches(&networkingv1.NetworkPolicy{}, handler.EnqueueRequestsFromMapFunc(tenantForObject)).
		Watches(&appsv1.Deployment{}, handler.EnqueueRequestsFromMapFunc(tenantForObject))

	if r.WatchRoutes {
		b = b.Watches(&gatewayv1.HTTPRoute{}, handler.EnqueueRequestsFromMapFunc(tenantForObject))
	}

	ctrlr, err := b.
		WithOptions(controller.Options{MaxConcurrentReconciles: r.MaxConcurrentReconciles}).
		Named("tenant").
		Build(r)
	if err != nil {
		return fmt.Errorf("build tenant controller: %w", err)
	}

	if !r.WatchRoutes {
		r.routeWatch = newRouteWatch(mgr.GetRESTMapper(), mgr.GetCache(), ctrlr)
	}

	return nil
}

func tenantForObject(_ context.Context, obj client.Object) []reconcile.Request {
	name, ok := obj.GetLabels()[tenancyv1alpha1.LabelTenant]
	if !ok || name == "" {
		return nil
	}

	return []reconcile.Request{{NamespacedName: types.NamespacedName{Name: name}}}
}
