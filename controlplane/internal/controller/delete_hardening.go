package controller

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/naming"
	"github.com/juanfont/headscale/controlplane/internal/pgprovision"
)

// Hardening of the deletion lifecycle from threat model section 8 (L2, L5,
// L6, L7). delete.go calls these; they are kept apart so each guard can be
// read, and tested, on its own.

// NamespaceIdentityPolicy names the ValidatingAdmissionPolicy and its
// binding (deploy/base/admission/tenant-namespace-identity.yaml) that
// confine the operator's cluster-wide `namespaces delete` to tenant
// namespaces (SEC-9).
const NamespaceIdentityPolicy = "tenant-namespace-identity"

// The operator reads the policy and binding before every namespace delete,
// and nothing else in admissionregistration.k8s.io.
// +kubebuilder:rbac:groups=admissionregistration.k8s.io,resources=validatingadmissionpolicies,verbs=get,resourceNames=tenant-namespace-identity
// +kubebuilder:rbac:groups=admissionregistration.k8s.io,resources=validatingadmissionpolicybindings,verbs=get,resourceNames=tenant-namespace-identity

// errNamespaceGuardNotEnforced means the admission policy that confines
// the operator's namespace deletes is absent or not enforcing, so the
// purge refuses to delete a namespace (fail closed, threat model L2).
var errNamespaceGuardNotEnforced = errors.New("namespace delete guard is not enforced")

// loginRetryRequeue bounds the wait before a failed NOLOGIN at quiesce is
// retried during the grace period (threat model L6).
const loginRetryRequeue = time.Minute

// checkNamespaceDeleteGuard returns nil only when the namespace identity
// policy and its binding are installed and enforcing for namespace
// DELETE: the policy has failurePolicy Fail and matches namespace DELETE,
// and the binding names the policy, uses validationActions Deny and does
// not narrow what the policy matches. Without that, the operator's
// cluster-wide `namespaces delete` is confined only by its own code, so a
// stolen operator token could delete any namespace; the purge then stops
// before the delete (threat model L2). A cluster without the
// ValidatingAdmissionPolicy API (below Kubernetes 1.30) fails the same
// way. Both are read uncached, with get on exactly these names.
func (r *TenantReconciler) checkNamespaceDeleteGuard(ctx context.Context) error {
	key := client.ObjectKey{Name: NamespaceIdentityPolicy}

	policy := &admissionregistrationv1.ValidatingAdmissionPolicy{}
	if err := r.APIReader.Get(ctx, key, policy); err != nil {
		return guardReadError("ValidatingAdmissionPolicy", err)
	}

	if err := policyEnforcesNamespaceDelete(policy); err != nil {
		return err
	}

	binding := &admissionregistrationv1.ValidatingAdmissionPolicyBinding{}
	if err := r.APIReader.Get(ctx, key, binding); err != nil {
		return guardReadError("ValidatingAdmissionPolicyBinding", err)
	}

	return bindingDeniesForPolicy(binding)
}

func guardReadError(kind string, err error) error {
	switch {
	case apierrors.IsNotFound(err):
		return fmt.Errorf("%w: %s %s not found; refusing to delete a namespace without it",
			errNamespaceGuardNotEnforced, kind, NamespaceIdentityPolicy)
	case isMissingAPI(err):
		return fmt.Errorf("%w: the cluster does not serve %s (admissionregistration.k8s.io/v1, Kubernetes 1.30+)",
			errNamespaceGuardNotEnforced, kind)
	default:
		return fmt.Errorf("get %s %s: %w", kind, NamespaceIdentityPolicy, err)
	}
}

func policyEnforcesNamespaceDelete(policy *admissionregistrationv1.ValidatingAdmissionPolicy) error {
	if policy.Spec.FailurePolicy == nil || *policy.Spec.FailurePolicy != admissionregistrationv1.Fail {
		return fmt.Errorf("%w: ValidatingAdmissionPolicy %s must have failurePolicy Fail",
			errNamespaceGuardNotEnforced, NamespaceIdentityPolicy)
	}

	if policy.Spec.MatchConstraints == nil || !slices.ContainsFunc(policy.Spec.MatchConstraints.ResourceRules,
		func(rule admissionregistrationv1.NamedRuleWithOperations) bool {
			return slices.Contains(rule.Resources, "namespaces") &&
				slices.Contains(rule.Operations, admissionregistrationv1.Delete)
		}) {
		return fmt.Errorf("%w: ValidatingAdmissionPolicy %s must match namespace DELETE",
			errNamespaceGuardNotEnforced, NamespaceIdentityPolicy)
	}

	return nil
}

func bindingDeniesForPolicy(binding *admissionregistrationv1.ValidatingAdmissionPolicyBinding) error {
	switch {
	case binding.Spec.PolicyName != NamespaceIdentityPolicy:
		return fmt.Errorf("%w: ValidatingAdmissionPolicyBinding %s binds policy %q, not %s",
			errNamespaceGuardNotEnforced, NamespaceIdentityPolicy, binding.Spec.PolicyName, NamespaceIdentityPolicy)
	case !slices.Contains(binding.Spec.ValidationActions, admissionregistrationv1.Deny):
		return fmt.Errorf("%w: ValidatingAdmissionPolicyBinding %s must use validationActions Deny (has %v)",
			errNamespaceGuardNotEnforced, NamespaceIdentityPolicy, binding.Spec.ValidationActions)
	case binding.Spec.MatchResources != nil:
		return fmt.Errorf("%w: ValidatingAdmissionPolicyBinding %s must not narrow matchResources",
			errNamespaceGuardNotEnforced, NamespaceIdentityPolicy)
	}

	return nil
}

// LoginDisabler is implemented by a DatabaseProvisioner that can revoke a
// tenant role's LOGIN (*pgprovision.Provisioner). It is optional: a
// provisioner without it skips the step.
type LoginDisabler interface {
	// DisableLogin sets role name NOLOGIN when it is stamped with
	// ownerUID; disabled reports whether it was.
	DisableLogin(ctx context.Context, name, ownerUID string) (disabled bool, err error)
}

var _ LoginDisabler = (*pgprovision.Provisioner)(nil)

// disableTenantLogin sets the tenant's database role NOLOGIN at quiesce
// (threat model L6), so the credential kept in the tenant namespace during
// the grace period cannot open a session. Only a role stamped with this
// Tenant's UID is touched. The caller logs a failure and retries; it never
// blocks the quiesce.
func (r *TenantReconciler) disableTenantLogin(ctx context.Context, tenant *tenancyv1alpha1.Tenant) error {
	uid := string(tenant.UID)
	if naming.Validate(tenant.Name) != nil || pgprovision.ValidateOwnerUID(uid) != nil {
		return nil
	}

	admin, res := r.loadAdminConfig(ctx)
	if !res.ok {
		return errors.New(res.message)
	}

	factory := r.NewProvisioner
	if factory == nil {
		factory = NewPostgresProvisioner
	}

	disabler, ok := factory(admin, r.dbConnectionLimit()).(LoginDisabler)
	if !ok {
		return nil
	}

	role := naming.Derive(tenant.Name).DatabaseName

	disabled, err := disabler.DisableLogin(ctx, role, uid)
	if err != nil {
		return fmt.Errorf("set role %s NOLOGIN: %w", role, err)
	}

	logf.FromContext(ctx).V(1).Info("tenant database role login disabled for the grace period", "role", role, "disabled", disabled)

	return nil
}

// purgeAfterFor is the grace clock (threat model L5). With D the deletion
// timestamp and G the configured grace period:
//
//   - The result is never earlier than D + G, whatever the annotation says,
//     and the maximum is taken on every reconcile, so patching the
//     annotation to an earlier time never shortens the grace period.
//   - recorded is status.purgeAfter, written only by the operator once it
//     has quiesced this deletion. Until it is set, any purge-after
//     annotation predates the operator's own (a value carried by a
//     re-applied manifest, or set before deletion) and is ignored; the
//     clock is max(D + G, now + G), where now is this first quiesce. That
//     keeps the upgrade rule of release-tenant-resources: a Tenant deleted
//     under an operator that never quiesced it gets a full grace period
//     from the first quiesce after the upgrade, not from its old D.
//   - Once recorded is set, the clock is max(D + G, recorded, annotation):
//     an operator may extend it by patching the annotation to a later
//     time, and the extension is then recorded and cannot be undone. An
//     unparseable annotation is ignored (and rewritten by the caller).
//
// A changed --deletion-grace-period moves D + G: a longer one extends an
// in-flight grace period, a shorter one never shortens it below recorded.
// The result is rounded up to whole seconds, the annotation's precision.
func purgeAfterFor(deletedAt time.Time, recorded *metav1.Time, annotation string, now time.Time, grace time.Duration) time.Time {
	purgeAfter := deletedAt.Add(grace)

	if recorded == nil {
		return ceilSecond(later(purgeAfter, now.Add(grace)))
	}

	purgeAfter = later(purgeAfter, recorded.Time)

	if fromAnnotation, err := time.Parse(time.RFC3339, annotation); err == nil {
		purgeAfter = later(purgeAfter, fromAnnotation)
	}

	return ceilSecond(purgeAfter)
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}

	return a
}

// ceilSecond rounds t up to a whole second, in UTC.
func ceilSecond(t time.Time) time.Time {
	t = t.UTC()
	if truncated := t.Truncate(time.Second); !truncated.Equal(t) {
		return truncated.Add(time.Second)
	}

	return t
}

// statusListsPrefixes reports whether the Tenant's status still names an
// address prefix, i.e. it was allocated and the release has not been
// confirmed by a ledger that holds it.
func statusListsPrefixes(tenant *tenancyv1alpha1.Tenant) bool {
	return tenant.Status.IPv4Prefix != "" || tenant.Status.IPv6Prefix != ""
}
