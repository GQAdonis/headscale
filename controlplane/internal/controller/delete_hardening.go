package controller

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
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
// DELETE (namespaceGuardEnforced). Without that, the operator's
// cluster-wide `namespaces delete` is confined only by its own code, so a
// stolen operator token could delete any namespace; the purge then stops
// before the delete (threat model L2). A cluster without the
// ValidatingAdmissionPolicy API (below Kubernetes 1.30) fails the same
// way. Both are read uncached, with get on exactly these names.
func (r *TenantReconciler) checkNamespaceDeleteGuard(ctx context.Context) error {
	return CheckNamespaceDeleteGuard(ctx, r.APIReader)
}

// CheckNamespaceDeleteGuard is checkNamespaceDeleteGuard on reader. The
// operator also calls it at start and logs a warning when it fails
// (security review R-03), so a broken guard is visible before a purge
// stops on it; start is never blocked.
//
// What it checks, on the policy:
//
//   - failurePolicy Fail, and a matchConstraints resource rule for
//     namespace DELETE;
//   - no matchConditions, no excludeResourceRules, and no namespace or
//     object selector with requirements (the API server defaults both to
//     {}, which matches everything, so empty is accepted): any of them
//     could exempt a namespace from the policy;
//   - the rule-5 validation, the one that confines the operator's
//     deletes, present with its expression exactly as shipped in
//     deploy/base/admission/tenant-namespace-identity.yaml (compared
//     after collapsing whitespace, so YAML folding does not matter), and
//     the variables it reads, isDelete, oldT and oldUID, also as shipped.
//     isOperator is only required to exist and to compare
//     request.userInfo.username, since an overlay patches the
//     ServiceAccount name in it.
//
// and on the binding: it names the policy, uses validationActions Deny,
// and has no matchResources (so no selectors or exclusions) and no
// paramRef.
//
// This is a shape check of the shipped objects, not a proof of their
// effect: someone able to rewrite the policy can still weaken it in ways
// the check does not model (for example isOperator), but every way the
// security review listed (R-03) is refused.
func CheckNamespaceDeleteGuard(ctx context.Context, reader client.Reader) error {
	key := client.ObjectKey{Name: NamespaceIdentityPolicy}

	policy := &admissionregistrationv1.ValidatingAdmissionPolicy{}
	if err := reader.Get(ctx, key, policy); err != nil {
		return guardReadError("ValidatingAdmissionPolicy", err)
	}

	if err := policyEnforcesNamespaceDelete(policy); err != nil {
		return err
	}

	binding := &admissionregistrationv1.ValidatingAdmissionPolicyBinding{}
	if err := reader.Get(ctx, key, binding); err != nil {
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

// The rule-5 validation and the variables it reads, exactly as shipped in
// deploy/base/admission/tenant-namespace-identity.yaml (whitespace
// collapsed). Changing that file's rule 5 means changing these; the
// envtest TestEnvtest_* guard case reads the shipped file and fails when
// they disagree.
const (
	guardRule5Expression = "!variables.isDelete || !variables.isOperator || " +
		"(variables.oldT != '' && variables.oldUID != '' && oldObject.metadata.name == 'tenant-' + variables.oldT)"
	guardIsDeleteExpression = "request.operation == 'DELETE'"
	guardOldTExpression     = "oldObject != null && has(oldObject.metadata.labels) && " +
		"'tenancy.know-me.tools/tenant' in oldObject.metadata.labels ? " +
		"oldObject.metadata.labels['tenancy.know-me.tools/tenant'] : ''"
	guardOldUIDExpression = "oldObject != null && has(oldObject.metadata.annotations) && " +
		"'tenancy.know-me.tools/tenant-uid' in oldObject.metadata.annotations ? " +
		"oldObject.metadata.annotations['tenancy.know-me.tools/tenant-uid'] : ''"
	// guardIsOperatorReference must appear in variable isOperator.
	guardIsOperatorReference = "request.userInfo.username"
)

func guardPolicyError(format string, args ...any) error {
	return fmt.Errorf("%w: ValidatingAdmissionPolicy %s "+format,
		append([]any{errNamespaceGuardNotEnforced, NamespaceIdentityPolicy}, args...)...)
}

func policyEnforcesNamespaceDelete(policy *admissionregistrationv1.ValidatingAdmissionPolicy) error {
	spec := policy.Spec

	if spec.FailurePolicy == nil || *spec.FailurePolicy != admissionregistrationv1.Fail {
		return guardPolicyError("must have failurePolicy Fail")
	}

	if spec.MatchConstraints == nil || !slices.ContainsFunc(spec.MatchConstraints.ResourceRules,
		ruleCoversNamespaceDelete) {
		return guardPolicyError("must match DELETE of core v1 namespaces at cluster scope, with no resourceNames")
	}

	if err := matchConstraintsUnnarrowed(spec); err != nil {
		return err
	}

	return policyHasRule5(spec)
}

// matchConstraintsUnnarrowed refuses anything that could exempt a
// namespace from a policy that otherwise matches namespace DELETE.
func matchConstraintsUnnarrowed(spec admissionregistrationv1.ValidatingAdmissionPolicySpec) error {
	mc := spec.MatchConstraints

	switch {
	case len(spec.MatchConditions) > 0:
		return guardPolicyError("must not have matchConditions")
	case len(mc.ExcludeResourceRules) > 0:
		return guardPolicyError("must not have matchConstraints.excludeResourceRules")
	case !selectorMatchesAll(mc.NamespaceSelector):
		return guardPolicyError("must not have a matchConstraints.namespaceSelector")
	case !selectorMatchesAll(mc.ObjectSelector):
		return guardPolicyError("must not have a matchConstraints.objectSelector")
	}

	return nil
}

// policyHasRule5 requires the rule-5 validation and the variables it reads
// as shipped.
func policyHasRule5(spec admissionregistrationv1.ValidatingAdmissionPolicySpec) error {
	if !slices.ContainsFunc(spec.Validations, func(v admissionregistrationv1.Validation) bool {
		return collapseSpace(v.Expression) == guardRule5Expression
	}) {
		return guardPolicyError("must keep the rule-5 validation that confines the operator's namespace deletes (%s)",
			guardRule5Expression)
	}

	variables := map[string]string{}
	for _, v := range spec.Variables {
		variables[v.Name] = collapseSpace(v.Expression)
	}

	for name, want := range map[string]string{
		"isDelete": guardIsDeleteExpression,
		"oldT":     guardOldTExpression,
		"oldUID":   guardOldUIDExpression,
	} {
		if variables[name] != want {
			return guardPolicyError("variable %s, read by rule 5, must be %q", name, want)
		}
	}

	if !strings.Contains(variables["isOperator"], guardIsOperatorReference) {
		return guardPolicyError("variable isOperator, read by rule 5, must compare %s", guardIsOperatorReference)
	}

	return nil
}

// selectorMatchesAll reports whether sel selects every object: nil, or
// {} with no labels and no expressions.
func selectorMatchesAll(sel *metav1.LabelSelector) bool {
	return sel == nil || (len(sel.MatchLabels) == 0 && len(sel.MatchExpressions) == 0)
}

// collapseSpace trims s and collapses every run of whitespace to a single
// space, so a YAML folded or literal block compares equal to its one-line
// form.
func collapseSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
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
	case binding.Spec.ParamRef != nil:
		return fmt.Errorf("%w: ValidatingAdmissionPolicyBinding %s must not set paramRef",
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
		return nil //nolint:nilerr // no role was provisioned for an invalid name or UID.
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

// ruleCoversNamespaceDelete reports whether rule matches DELETE of every
// core-group v1 Namespace: the API group, version, resource, operation and
// scope each name it (or "*"), and no resourceNames list narrows it (threat
// model L2, security re-review RR residual on R-03).
func ruleCoversNamespaceDelete(rule admissionregistrationv1.NamedRuleWithOperations) bool {
	matches := func(values []string, want string) bool {
		return slices.Contains(values, want) || slices.Contains(values, "*")
	}

	ops := make([]string, 0, len(rule.Operations))
	for _, op := range rule.Operations {
		ops = append(ops, string(op))
	}

	scopeOK := rule.Scope == nil || *rule.Scope == admissionregistrationv1.AllScopes ||
		*rule.Scope == admissionregistrationv1.ClusterScope

	return len(rule.ResourceNames) == 0 && scopeOK &&
		matches(rule.APIGroups, "") && matches(rule.APIVersions, "v1") &&
		matches(rule.Resources, "namespaces") && matches(ops, string(admissionregistrationv1.Delete))
}
