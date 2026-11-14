package controller

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/ipam"
	"github.com/juanfont/headscale/controlplane/internal/naming"
	"github.com/juanfont/headscale/controlplane/internal/pgprovision"
	"github.com/juanfont/headscale/controlplane/internal/workload"
)

// PrefixReleaser releases a tenant's address prefixes into quarantine.
// *ipam.Allocator implements it; tests substitute fakes to inject failures
// and to count release effects.
type PrefixReleaser interface {
	// Release moves the tenant's /22 and /64 together into quarantine. It
	// is idempotent: releasing an absent tenant is a no-op.
	Release(ctx context.Context, tenant string) error
	// Allocated reports whether the tenant still holds a live allocation.
	// A missing ledger reads as no allocation.
	Allocated(ctx context.Context, tenant string) (bool, error)
	// LedgerExists reports whether the address ledger exists, so a ledger
	// that vanished is not mistaken for a released allocation.
	LedgerExists(ctx context.Context) (bool, error)
	// Quarantined returns every quarantine record in the ledger, so a
	// missing allocation can be told apart from a released one.
	Quarantined(ctx context.Context) ([]ipam.QuarantineRecord, error)
}

// Event reasons recorded on a Tenant during deletion.
const (
	eventReasonSkippedNotOwned = "SkippedNotOwned"
	eventReasonPurged          = "Purged"
	// eventReasonDatabaseStampMissing: the database was dropped through its
	// owner role's stamp because its own stamp was missing (threat model
	// L3); a tamper indicator.
	eventReasonDatabaseStampMissing = "DatabaseStampMissing"
	// eventReasonDatabaseStampForged: the database, owned by the role
	// stamped for this Tenant, carried another Tenant's stamp; it was
	// dropped (security review R-01). A tamper indicator.
	eventReasonDatabaseStampForged = "DatabaseStampForged"
	// eventReasonDependentDatabaseReopened: another database that refused
	// connections held a grant to the tenant role; the purge opened it to
	// revoke the grant and closed it again (security review R-02).
	eventReasonDependentDatabaseReopened = "DependentDatabaseReopened"
	// eventReasonDependentDatabaseLeftOpen: as DependentDatabaseReopened,
	// but closing it again failed, so it now accepts connections until an
	// admin runs ALTER DATABASE ... ALLOW_CONNECTIONS false (security
	// review RR-03).
	eventReasonDependentDatabaseLeftOpen = "DependentDatabaseLeftOpen"
)

// skippedNotOwned prefixes every note about an object the purge left in
// place because it does not carry this Tenant's ownership stamp.
const skippedNotOwned = "skipped: not owned"

// deletionGracePeriod is the configured grace period; a zero or negative
// value (a reconciler built without cmd/operator's validation) means
// DefaultDeletionGracePeriod, so nothing is ever purged without one.
func (r *TenantReconciler) deletionGracePeriod() time.Duration {
	if r.Lifecycle.DeletionGracePeriod <= 0 {
		return DefaultDeletionGracePeriod
	}

	return r.Lifecycle.DeletionGracePeriod
}

// prefixReleaser is Releaser, or the Allocator when Releaser is nil.
func (r *TenantReconciler) prefixReleaser() (PrefixReleaser, error) {
	if r.Releaser != nil {
		return r.Releaser, nil
	}

	if r.Allocator == nil {
		return nil, errors.New("no address allocator configured")
	}

	return r.Allocator, nil
}

// deletionOutcome is the result of one deletion reconcile.
type deletionOutcome struct {
	requeueAfter time.Duration
	// finalized means the finalizer was removed: the Tenant is gone and
	// its status must not be written.
	finalized bool
}

// reconcileDelete runs the two-phase deletion (release-tenant-resources
// decisions 1-9, 11). Once a deletion timestamp is set the delete flow owns
// the Tenant: spec.suspend is ignored and the provisioning stages never
// run, so the route and replicas are never restored.
//
//   - Quiesce, on every deletion reconcile: record purge-after (see
//     purgeAfterFor for the grace clock), scale the Deployment to 0, delete
//     the HTTPRoute and set the tenant role NOLOGIN. Namespace, PVC,
//     Secrets, database and role are kept. Deleting=True/GracePeriod.
//   - Purge, once now >= purge-after, in strict order, each step checking
//     observed state first so a restart or leader change resumes at the
//     first unfinished step: (1) drop database and role, (2) delete
//     namespace tenant-<name> and wait until it is gone, (3) release the
//     prefixes into quarantine, (4) remove the finalizer.
//     Deleting=True/Purging; any error on an owned object sets
//     Deleting=False/PurgeFailed, keeps the finalizer and is returned for
//     backoff. Prefixes are never released before steps 1 and 2 are
//     confirmed. Step 2 runs only while the namespace identity admission
//     policy is installed and enforcing (checkNamespaceDeleteGuard); while
//     the owned namespace still has to be deleted, that guard is checked
//     before step 1 too, so a broken guard stops the purge before anything
//     irreversible (security review R-04). Step 3 treats a missing address
//     ledger, or a missing allocation without its quarantine record, as an
//     error while the Tenant still lists prefixes.
func (r *TenantReconciler) reconcileDelete(ctx context.Context, tenant *tenancyv1alpha1.Tenant) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(tenant, tenancyv1alpha1.DeletionGuardFinalizer) {
		return ctrl.Result{}, nil
	}

	purgeAfter, err := r.ensurePurgeAfter(ctx, tenant)
	if err != nil {
		return ctrl.Result{}, err
	}

	before := tenant.DeepCopy()

	tenant.Status.PurgeAfter = &metav1.Time{Time: purgeAfter}

	workCtx, cancel := context.WithTimeout(ctx, ReconcileTimeout)
	outcome, workErr := r.runDeletion(workCtx, tenant, purgeAfter)

	cancel()

	if outcome.finalized {
		return ctrl.Result{}, nil
	}

	statusCtx, cancelStatus := context.WithTimeout(context.WithoutCancel(ctx), statusWriteTimeout)
	defer cancelStatus()

	if err := r.patchStatus(statusCtx, before, tenant); err != nil {
		return ctrl.Result{}, errors.Join(workErr, err)
	}

	return ctrl.Result{RequeueAfter: outcome.requeueAfter}, workErr
}

// ensurePurgeAfter returns the Tenant's purge time (purgeAfterFor: never
// before deletionTimestamp + grace, an annotation that predates the first
// quiesce ignored) and makes the purge-after annotation say exactly that,
// overwriting a missing, earlier, unparseable or pre-deletion value. The
// write uses optimistic locking: of two racing reconcilers exactly one
// writes, and the other retries and reads it.
func (r *TenantReconciler) ensurePurgeAfter(ctx context.Context, tenant *tenancyv1alpha1.Tenant) (time.Time, error) {
	deletedAt := r.now()
	if tenant.DeletionTimestamp != nil {
		deletedAt = tenant.DeletionTimestamp.Time
	}

	raw, hadAnnotation := tenant.Annotations[tenancyv1alpha1.AnnotationPurgeAfter]
	purgeAfter := purgeAfterFor(deletedAt, tenant.Status.PurgeAfter, raw, r.now(), r.deletionGracePeriod())
	want := purgeAfter.Format(time.RFC3339)

	if raw == want {
		return purgeAfter, nil
	}

	patched := tenant.DeepCopy()
	if patched.Annotations == nil {
		patched.Annotations = map[string]string{}
	}

	patched.Annotations[tenancyv1alpha1.AnnotationPurgeAfter] = want

	if err := r.Patch(ctx, patched, client.MergeFromWithOptions(tenant, client.MergeFromWithOptimisticLock{})); err != nil {
		return time.Time{}, fmt.Errorf("record %s: %w", tenancyv1alpha1.AnnotationPurgeAfter, err)
	}

	*tenant = *patched

	log := logf.FromContext(ctx)

	switch {
	case tenant.Status.PurgeAfter == nil:
		log.Info("tenant deletion started; resources are kept until purge-after",
			"purgeAfter", want, "gracePeriod", r.deletionGracePeriod().String(), "ignoredAnnotation", raw)
	case hadAnnotation:
		log.Info("purge-after annotation corrected; the grace period is never shortened",
			"purgeAfter", want, "annotation", raw)
	default:
		log.Info("purge-after annotation restored", "purgeAfter", want)
	}

	return purgeAfter, nil
}

// runDeletion quiesces the tenant and, once purgeAfter has passed, purges.
func (r *TenantReconciler) runDeletion(ctx context.Context, tenant *tenancyv1alpha1.Tenant, purgeAfter time.Time) (deletionOutcome, error) {
	if err := r.quiesce(ctx, tenant); err != nil {
		r.setCondition(tenant, tenancyv1alpha1.ConditionDeleting, metav1.ConditionFalse, tenancyv1alpha1.ReasonAPIError,
			"quiesce: "+err.Error())

		return deletionOutcome{}, fmt.Errorf("quiesce deleted tenant: %w", err)
	}

	// Threat model L6: never blocks the quiesce; retried within a minute.
	loginErr := r.disableTenantLogin(ctx, tenant)
	if loginErr != nil {
		logf.FromContext(ctx).Error(loginErr, "could not disable the tenant database role's login; retrying")
	}

	now := r.now()
	if now.Before(purgeAfter) {
		ids := naming.Derive(tenant.Name)
		r.setCondition(tenant, tenancyv1alpha1.ConditionDeleting, metav1.ConditionTrue, tenancyv1alpha1.ReasonGracePeriod,
			fmt.Sprintf("instance scaled to 0 and route removed; namespace %s, its PVC and Secrets, database and role %s "+
				"and the address prefixes are kept until %s", ids.Namespace, ids.DatabaseName, purgeAfter.Format(time.RFC3339)))

		requeue := purgeAfter.Sub(now)
		if loginErr != nil {
			requeue = min(requeue, loginRetryRequeue)
		}

		return deletionOutcome{requeueAfter: requeue}, nil
	}

	return r.purge(ctx, tenant)
}

// ownedNamespace returns tenant-<name> when it exists and carries this
// Tenant's label and UID annotation; owned is false for a foreign namespace
// and found is false when it does not exist.
func (r *TenantReconciler) ownedNamespace(ctx context.Context, tenant *tenancyv1alpha1.Tenant) (ns *corev1.Namespace, found, owned bool, err error) {
	ns = &corev1.Namespace{}
	name := naming.Derive(tenant.Name).Namespace

	err = r.APIReader.Get(ctx, client.ObjectKey{Name: name}, ns)
	switch {
	case apierrors.IsNotFound(err):
		return nil, false, false, nil
	case err != nil:
		return nil, false, false, fmt.Errorf("get namespace %s: %w", name, err)
	}

	owned = string(tenant.UID) != "" &&
		ns.Labels[tenancyv1alpha1.LabelTenant] == tenant.Name &&
		ns.Annotations[tenancyv1alpha1.AnnotationTenantUID] == string(tenant.UID)

	return ns, true, owned, nil
}

// quiesce scales the tenant Deployment to 0 and deletes its HTTPRoute
// (decision 9). Nothing is done in a namespace that is gone, terminating,
// or not owned by this Tenant. It is idempotent and runs on every deletion
// reconcile, so a route or replica restored by someone else is removed
// again.
func (r *TenantReconciler) quiesce(ctx context.Context, tenant *tenancyv1alpha1.Tenant) error {
	if naming.Validate(tenant.Name) != nil {
		return nil //nolint:nilerr // an invalid name was never provisioned: nothing to quiesce.
	}

	ns, found, owned, err := r.ownedNamespace(ctx, tenant)
	if err != nil || !found || !owned || !ns.DeletionTimestamp.IsZero() {
		return err
	}

	// The quiesce writes below run under the tenant RoleBinding. It can be
	// missing (a crash between namespace creation and binding, or an admin
	// removed it), so restore it first, exactly as the create path does.
	// Only reached for a namespace this Tenant owns that is not terminating.
	if err := r.ensureQuiesceRBAC(ctx, ns.Name, tenant); err != nil {
		return err
	}

	route := &gatewayv1.HTTPRoute{ObjectMeta: metav1.ObjectMeta{Namespace: ns.Name, Name: workload.RouteName}}
	if err := r.Delete(ctx, route); err != nil && !apierrors.IsNotFound(err) && !isMissingAPI(err) {
		return fmt.Errorf("delete HTTPRoute %s/%s: %w", ns.Name, workload.RouteName, err)
	}

	scaled, err := r.scaleDeploymentToZero(ctx, ns.Name)
	if err != nil {
		return err
	}

	if scaled {
		logf.FromContext(ctx).Info("quiesced deleted tenant", "namespace", ns.Name)
	}

	return nil
}

// ensureQuiesceRBAC re-ensures the tenant RoleBinding before quiesce and
// turns a failed stage into an error naming the binding.
func (r *TenantReconciler) ensureQuiesceRBAC(ctx context.Context, namespace string, tenant *tenancyv1alpha1.Tenant) error {
	_, res := r.ensureTenantRBAC(ctx, namespace, tenant)
	if res.ok {
		return nil
	}

	if res.err != nil {
		return fmt.Errorf("ensure RoleBinding %s/%s before quiesce: %w", namespace, OperatorRoleBindingName, res.err)
	}

	return fmt.Errorf("ensure RoleBinding %s/%s before quiesce: %s", namespace, OperatorRoleBindingName, res.message)
}

// scaleDeploymentToZero sets the tenant Deployment in namespace to 0
// replicas, leaving the rest of its spec as it is. scaled is false when the
// Deployment is absent or already at 0. The caller has checked that the
// namespace belongs to the Tenant.
func (r *TenantReconciler) scaleDeploymentToZero(ctx context.Context, namespace string) (scaled bool, err error) {
	d := &appsv1.Deployment{}

	err = r.APIReader.Get(ctx, client.ObjectKey{Namespace: namespace, Name: workload.DeploymentName}, d)
	switch {
	case apierrors.IsNotFound(err):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("get Deployment %s/%s: %w", namespace, workload.DeploymentName, err)
	}

	if d.Spec.Replicas != nil && *d.Spec.Replicas == 0 {
		return false, nil
	}

	patched := d.DeepCopy()
	patched.Spec.Replicas = ptr.To[int32](0)

	if err := r.Patch(ctx, patched, client.MergeFrom(d)); err != nil {
		return false, fmt.Errorf("scale Deployment %s/%s to 0: %w", namespace, workload.DeploymentName, err)
	}

	return true, nil
}

// purge runs the purge steps in order (decision 2).
func (r *TenantReconciler) purge(ctx context.Context, tenant *tenancyv1alpha1.Tenant) (deletionOutcome, error) {
	if naming.Validate(tenant.Name) != nil {
		// Reconcile never provisions anything for an invalid name, so
		// there is nothing to drop, delete or release.
		return r.finalize(ctx, tenant, []string{"invalid tenant name: nothing was provisioned"})
	}

	ids := naming.Derive(tenant.Name)

	var notes []string

	if err := r.checkGuardBeforeDatabaseDrop(ctx, tenant); err != nil {
		return r.purgeFailed(tenant, "1 (namespace delete guard, checked before dropping database and role "+ids.DatabaseName+")", err, notes)
	}

	dbNotes, err := r.purgeDatabase(ctx, tenant)
	if err != nil {
		return r.purgeFailed(tenant, "1 (drop database and role "+ids.DatabaseName+")", err, notes)
	}

	notes = append(notes, dbNotes...)

	gone, nsNote, err := r.purgeNamespace(ctx, tenant)
	if err != nil {
		return r.purgeFailed(tenant, "2 (delete namespace "+ids.Namespace+")", err, notes)
	}

	if nsNote != "" {
		notes = append(notes, nsNote)
	}

	if !gone {
		r.setCondition(tenant, tenancyv1alpha1.ConditionDeleting, metav1.ConditionTrue, tenancyv1alpha1.ReasonPurging,
			withNotes(fmt.Sprintf("waiting for namespace %s to be deleted; address prefixes are released after it is gone",
				ids.Namespace), notes))

		return deletionOutcome{requeueAfter: namespaceBusyRequeue}, nil
	}

	if err := r.releasePrefixes(ctx, tenant); err != nil {
		return r.purgeFailed(tenant, "3 (release address prefixes)", err, notes)
	}

	return r.finalize(ctx, tenant, notes)
}

// checkGuardBeforeDatabaseDrop runs checkNamespaceDeleteGuard ahead of
// step 1 whenever step 2 will have to delete the owned namespace (it exists,
// carries this Tenant's identity and is not yet terminating). The database
// drop cannot be undone, so a guard that would stop step 2 must stop the
// purge before it, leaving the tenant whole rather than half-purged
// (security review R-04). purgeNamespace checks the guard again before the
// delete itself.
func (r *TenantReconciler) checkGuardBeforeDatabaseDrop(ctx context.Context, tenant *tenancyv1alpha1.Tenant) error {
	ns, found, owned, err := r.ownedNamespace(ctx, tenant)
	if err != nil {
		return err
	}

	if !found || !owned || !ns.DeletionTimestamp.IsZero() {
		return nil
	}

	return r.checkNamespaceDeleteGuard(ctx)
}

// finalize is step 4: the finalizer goes last, so until then the Tenant is
// the durable record that a purge is still owed.
func (r *TenantReconciler) finalize(ctx context.Context, tenant *tenancyv1alpha1.Tenant, notes []string) (deletionOutcome, error) {
	if !controllerutil.ContainsFinalizer(tenant, tenancyv1alpha1.DeletionGuardFinalizer) {
		return deletionOutcome{finalized: true}, nil
	}

	// The Deleting condition, with any "skipped: not owned" notes, is
	// written before the finalizer goes: a purge that finishes in one pass
	// (namespace already absent or not owned) never reaches the status
	// write in reconcileDelete.
	statusBase := tenant.DeepCopy()

	r.setCondition(tenant, tenancyv1alpha1.ConditionDeleting, metav1.ConditionTrue, tenancyv1alpha1.ReasonPurging,
		withNotes("database, namespace and address prefixes released; removing the finalizer", notes))

	if err := r.patchStatus(ctx, statusBase, tenant); err != nil {
		if apierrors.IsNotFound(err) {
			return deletionOutcome{finalized: true}, nil
		}

		return deletionOutcome{}, fmt.Errorf("record Deleting condition before removing the finalizer: %w", err)
	}

	updated := tenant.DeepCopy()
	if !controllerutil.RemoveFinalizer(updated, tenancyv1alpha1.DeletionGuardFinalizer) {
		return deletionOutcome{finalized: true}, nil
	}

	if err := r.Patch(ctx, updated, client.MergeFromWithOptions(tenant, client.MergeFromWithOptimisticLock{})); err != nil {
		if apierrors.IsNotFound(err) {
			return deletionOutcome{finalized: true}, nil
		}

		if apierrors.IsConflict(err) {
			// Another reconcile changed the Tenant; retry from the top
			// (every earlier step is already done and is a no-op).
			return deletionOutcome{}, fmt.Errorf("remove deletion guard finalizer: %w", err)
		}

		return r.purgeFailed(tenant, "4 (remove finalizer)", err, notes)
	}

	r.recordEvent(ctx, tenant, corev1.EventTypeNormal, eventReasonPurged,
		withNotes("tenant purged: database, namespace and address prefixes released", notes))
	logf.FromContext(ctx).Info("tenant purged; finalizer removed")

	return deletionOutcome{finalized: true}, nil
}

// purgeFailed records Deleting=False/PurgeFailed naming the step, keeps the
// finalizer and returns the error so controller-runtime retries with
// backoff (decision 5).
func (r *TenantReconciler) purgeFailed(tenant *tenancyv1alpha1.Tenant, step string, err error, notes []string) (deletionOutcome, error) {
	r.setCondition(tenant, tenancyv1alpha1.ConditionDeleting, metav1.ConditionFalse, tenancyv1alpha1.ReasonPurgeFailed,
		withNotes(fmt.Sprintf("purge step %s failed: %v; retrying, the finalizer is kept and nothing later in the order has run", step, err), notes))

	return deletionOutcome{}, fmt.Errorf("purge step %s: %w", step, err)
}

// purgeDatabase is step 1. Drop is idempotent (absent objects are a no-op)
// and skips objects not stamped with this Tenant's UID; each skip is
// returned as a note and recorded in a Tenant event (decision 3).
func (r *TenantReconciler) purgeDatabase(ctx context.Context, tenant *tenancyv1alpha1.Tenant) ([]string, error) {
	ids := naming.Derive(tenant.Name)

	admin, res := r.loadAdminConfig(ctx)
	if !res.ok {
		return nil, errors.New(res.message)
	}

	factory := r.NewProvisioner
	if factory == nil {
		factory = NewPostgresProvisioner
	}

	result, err := factory(admin, r.dbConnectionLimit()).Drop(ctx, ids.DatabaseName, string(tenant.UID))

	r.recordReopenedDatabases(ctx, tenant, ids.DatabaseName, result.ReopenedDatabases)

	if err != nil {
		// Any error (Postgres unreachable, ErrCapacityLockBusy, a grant in
		// another database that cannot be revoked) is retried with
		// backoff; result says what was dropped before it. Drop's error
		// names the database that blocked it.
		return nil, fmt.Errorf("drop %s on %s (database dropped: %t, role dropped: %t): %w",
			ids.DatabaseName, admin.Address(), result.DatabaseDropped, result.RoleDropped, err)
	}

	var notes []string

	if result.DatabaseSkippedNotOwned {
		notes = append(notes, fmt.Sprintf("%s: database %s left in place", skippedNotOwned, ids.DatabaseName))
	}

	if result.RoleSkippedNotOwned {
		notes = append(notes, fmt.Sprintf("%s: role %s left in place", skippedNotOwned, ids.DatabaseName))
	}

	for _, note := range notes {
		r.recordSkip(ctx, tenant, note)
	}

	switch {
	case result.DatabaseStampForged:
		r.recordEvent(ctx, tenant, corev1.EventTypeWarning, eventReasonDatabaseStampForged,
			fmt.Sprintf("database %s carried another Tenant's ownership stamp although its owner, role %s, is stamped for "+
				"this Tenant; no Tenant's role is ever allowed to own another Tenant's database, so the stamp was written by "+
				"the tenant, and the database was dropped", ids.DatabaseName, ids.DatabaseName))
	case result.DatabaseAttributedByRole:
		r.recordEvent(ctx, tenant, corev1.EventTypeWarning, eventReasonDatabaseStampMissing,
			fmt.Sprintf("database %s carried no ownership stamp for this Tenant; it was dropped because its owner, role %s, "+
				"is stamped for this Tenant (the stamp may have been removed by the tenant)", ids.DatabaseName, ids.DatabaseName))
	}

	logf.FromContext(ctx).Info("purge step 1 done", "database", ids.DatabaseName,
		"databaseDropped", result.DatabaseDropped, "roleDropped", result.RoleDropped,
		"databaseSkippedNotOwned", result.DatabaseSkippedNotOwned, "roleSkippedNotOwned", result.RoleSkippedNotOwned,
		"databaseAttributedByRole", result.DatabaseAttributedByRole, "databaseStampForged", result.DatabaseStampForged,
		"reopenedDatabases", result.ReopenedDatabases)

	return notes, nil
}

// recordReopenedDatabases records, in a Warning event, each database that
// refused connections and that Drop opened to revoke a grant to role
// (security review R-02). Another tenant owns such a database; refusing
// connections after granting to this tenant's role is how it would block
// the purge. The event is worded from the restore outcome Drop reports
// (security review RR-03): DependentDatabaseReopened when the database
// refuses connections again, DependentDatabaseLeftOpen, naming the manual
// fix, when it was left accepting them. It is recorded whether or not Drop
// then succeeded.
func (r *TenantReconciler) recordReopenedDatabases(
	ctx context.Context,
	tenant *tenancyv1alpha1.Tenant,
	role string,
	databases []pgprovision.ReopenedDatabase,
) {
	for _, database := range databases {
		if database.Restored {
			r.recordEvent(ctx, tenant, corev1.EventTypeWarning, eventReasonDependentDatabaseReopened,
				fmt.Sprintf("database %s refused connections but held a grant to role %s; it was opened to connections as "+
					"the Postgres admin to revoke the grant, and it was set to refuse connections again", database.Name, role))

			continue
		}

		r.recordEvent(ctx, tenant, corev1.EventTypeWarning, eventReasonDependentDatabaseLeftOpen,
			fmt.Sprintf("database %s refused connections but held a grant to role %s; it was opened to connections as "+
				"the Postgres admin to revoke the grant, and setting it to refuse connections again failed, so it now "+
				"accepts connections: as the Postgres admin, run ALTER DATABASE %s ALLOW_CONNECTIONS false",
				database.Name, role, quoteIdentifier(database.Name)))
	}
}

// quoteIdentifier quotes name as a Postgres identifier for a command shown
// to an operator.
func quoteIdentifier(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// purgeNamespace is step 2: it deletes tenant-<name> and reports gone only
// once a GET returns NotFound, not merely Terminating. A namespace that
// does not carry this Tenant's label and UID was never adopted; it is left
// in place and reported as skipped.
func (r *TenantReconciler) purgeNamespace(ctx context.Context, tenant *tenancyv1alpha1.Tenant) (gone bool, note string, err error) {
	ns, found, owned, err := r.ownedNamespace(ctx, tenant)

	switch {
	case err != nil:
		return false, "", err
	case !found:
		return true, "", nil
	case !owned:
		note = fmt.Sprintf("%s: namespace %s left in place", skippedNotOwned, ns.Name)
		r.recordSkip(ctx, tenant, note)

		return true, note, nil
	case !ns.DeletionTimestamp.IsZero():
		return false, "", nil
	}

	// Threat model L2: the operator's namespaces delete is cluster-wide;
	// only the admission policy confines it, so it must be enforcing.
	if err := r.checkNamespaceDeleteGuard(ctx); err != nil {
		return false, "", err
	}

	// The UID precondition makes sure the namespace deleted is the one just
	// checked, not a replacement created in between.
	err = r.Delete(ctx, ns, client.Preconditions{UID: &ns.UID}, client.PropagationPolicy(metav1.DeletePropagationBackground))
	if apierrors.IsNotFound(err) {
		return true, "", nil
	}

	if err != nil {
		return false, "", fmt.Errorf("delete namespace %s: %w", ns.Name, err)
	}

	logf.FromContext(ctx).Info("purge step 2: tenant namespace deletion requested", "namespace", ns.Name)

	return false, "", nil
}

// releasePrefixes is step 3. A tenant with no live allocation has already
// been released (or never allocated), so Release is not called again.
// Release is itself an idempotent CAS write, so two racing reconcilers
// still produce exactly one quarantine record (decision 6). A ledger that
// is missing altogether while the Tenant's status still lists prefixes has
// lost the allocation and its quarantine records; that is an error, not
// "nothing to release" (threat model L7).
func (r *TenantReconciler) releasePrefixes(ctx context.Context, tenant *tenancyv1alpha1.Tenant) error {
	releaser, err := r.prefixReleaser()
	if err != nil {
		return err
	}

	allocated, err := releaser.Allocated(ctx, tenant.Name)
	if err != nil {
		return fmt.Errorf("read allocation: %w", err)
	}

	if !allocated {
		return r.checkReleased(ctx, releaser, tenant)
	}

	if err := releaser.Release(ctx, tenant.Name); err != nil {
		return fmt.Errorf("release: %w", err)
	}

	logf.FromContext(ctx).Info("purge step 3: address prefixes released into quarantine")

	return nil
}

// checkReleased decides whether a missing allocation means the prefixes
// were already released. It fails when the Tenant lists prefixes but the
// ledger that should hold them does not exist (threat model L7), and, with
// a prefix quarantine configured, when no quarantine.<tenant>.* record
// holds exactly the prefixes the status lists (security review R-05a): an
// allocation key deleted from the ledger would otherwise read as released
// and put the prefixes back in the pool at once. The record found is the
// one this purge's Release wrote (on an earlier reconcile, or by a racing
// replica), so a resumed purge passes.
func (r *TenantReconciler) checkReleased(ctx context.Context, releaser PrefixReleaser, tenant *tenancyv1alpha1.Tenant) error {
	if !statusListsPrefixes(tenant) {
		return nil
	}

	exists, err := releaser.LedgerExists(ctx)
	if err != nil {
		return fmt.Errorf("read address ledger: %w", err)
	}

	if !exists {
		return fmt.Errorf("the address ledger is missing although status lists prefixes %s and %s; "+
			"their quarantine cannot be recorded, so the purge is held until the ledger is restored",
			tenant.Status.IPv4Prefix, tenant.Status.IPv6Prefix)
	}

	if r.Lifecycle.PrefixQuarantine <= 0 {
		return nil
	}

	records, err := releaser.Quarantined(ctx)
	if err != nil {
		return fmt.Errorf("read quarantine records: %w", err)
	}

	if slices.ContainsFunc(records, func(rec ipam.QuarantineRecord) bool { return quarantineMatches(rec, tenant) }) {
		return nil
	}

	return fmt.Errorf("allocation missing without quarantine: the address ledger holds no allocation for tenant %s and "+
		"no quarantine record for prefixes %s and %s, so they were not released by this purge; the purge is held "+
		"until the allocation is restored to the ledger", tenant.Name, tenant.Status.IPv4Prefix, tenant.Status.IPv6Prefix)
}

// quarantineMatches reports whether rec is the Tenant's and holds exactly
// the prefixes its status lists (an empty status prefix must be unset in
// the record too).
func quarantineMatches(rec ipam.QuarantineRecord, tenant *tenancyv1alpha1.Tenant) bool {
	return rec.Tenant == tenant.Name &&
		prefixString(rec.IPv4) == tenant.Status.IPv4Prefix &&
		prefixString(rec.IPv6) == tenant.Status.IPv6Prefix
}

func prefixString(p netip.Prefix) string {
	if !p.IsValid() {
		return ""
	}

	return p.String()
}

// withNotes appends skip notes to a condition message.
func withNotes(message string, notes []string) string {
	if len(notes) == 0 {
		return message
	}

	return message + "; " + strings.Join(notes, "; ")
}

// recordSkip records a not-owned skip once: no event is written while the
// Deleting condition already carries the same note.
func (r *TenantReconciler) recordSkip(ctx context.Context, tenant *tenancyv1alpha1.Tenant, note string) {
	if cond := meta.FindStatusCondition(tenant.Status.Conditions, tenancyv1alpha1.ConditionDeleting); cond != nil &&
		strings.Contains(cond.Message, note) {
		return
	}

	r.recordEvent(ctx, tenant, corev1.EventTypeWarning, eventReasonSkippedNotOwned, note)
}

// recordEvent writes a core Event about the Tenant into the operator's own
// namespace, where its Role already grants events create. A cluster-scoped
// object's events would otherwise go to namespace default, which would need
// cluster-wide event access.
// `kubectl get events -A --field-selector involvedObject.name=<tenant>`
// finds it there. Failure to write an event is logged, never fatal.
func (r *TenantReconciler) recordEvent(ctx context.Context, tenant *tenancyv1alpha1.Tenant, eventType, reason, message string) {
	now := metav1.NewTime(r.now())
	event := &corev1.Event{
		ObjectMeta: metav1.ObjectMeta{
			// GenerateName: several events can share one timestamp.
			GenerateName: tenant.Name + ".",
			Namespace:    r.operatorServiceAccount().Namespace,
		},
		// The API server refuses a core/v1 Event (no eventTime) whose
		// involvedObject.namespace differs from its own namespace unless
		// the event is in default, so the cluster-scoped Tenant is
		// referenced in the operator namespace the event lives in.
		InvolvedObject: corev1.ObjectReference{
			APIVersion: tenancyv1alpha1.GroupVersion.String(),
			Kind:       "Tenant",
			Namespace:  r.operatorServiceAccount().Namespace,
			Name:       tenant.Name,
			UID:        tenant.UID,
		},
		Type:                eventType,
		Reason:              reason,
		Message:             message,
		Source:              corev1.EventSource{Component: "controlplane-operator"},
		ReportingController: "tenancy.know-me.tools/controlplane-operator",
		ReportingInstance:   "controlplane-operator",
		Action:              "Delete",
		FirstTimestamp:      now,
		LastTimestamp:       now,
		Count:               1,
	}

	if err := r.Create(ctx, event); err != nil {
		logf.FromContext(ctx).Error(err, "record tenant event", "reason", reason)
	}
}
