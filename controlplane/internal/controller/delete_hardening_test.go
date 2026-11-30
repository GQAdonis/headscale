package controller

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/ipam"
	"github.com/juanfont/headscale/controlplane/internal/pgprovision"
)

// Tests for the threat model section 8 fixes in delete_hardening.go (L2,
// L3, L5, L6, L7), on the fake client. The envtest cases in
// delete_envtest_test.go run the same purge against the shipped admission
// policy and RBAC.

// namespaceGuardPolicy and namespaceGuardBinding mirror
// deploy/base/admission/tenant-namespace-identity.yaml in the fields the
// purge checks.
func namespaceGuardPolicy() *admissionregistrationv1.ValidatingAdmissionPolicy {
	return &admissionregistrationv1.ValidatingAdmissionPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: NamespaceIdentityPolicy},
		Spec: admissionregistrationv1.ValidatingAdmissionPolicySpec{
			FailurePolicy: ptr.To(admissionregistrationv1.Fail),
			MatchConstraints: &admissionregistrationv1.MatchResources{
				ResourceRules: []admissionregistrationv1.NamedRuleWithOperations{{
					RuleWithOperations: admissionregistrationv1.RuleWithOperations{
						Operations: []admissionregistrationv1.OperationType{
							admissionregistrationv1.Create, admissionregistrationv1.Update, admissionregistrationv1.Delete,
						},
						Rule: admissionregistrationv1.Rule{
							APIGroups: []string{""}, APIVersions: []string{"v1"}, Resources: []string{"namespaces"},
						},
					},
				}},
				// The API server defaults both selectors to {}.
				NamespaceSelector: &metav1.LabelSelector{},
				ObjectSelector:    &metav1.LabelSelector{},
			},
			Variables: []admissionregistrationv1.Variable{
				{Name: "isOperator", Expression: "request.userInfo.username == 'system:serviceaccount:controlplane-system:controlplane-operator'"},
				{Name: "isDelete", Expression: guardIsDeleteExpression},
				// Folded the way the YAML block scalar is, to show whitespace
				// does not matter.
				{Name: "oldT", Expression: "oldObject != null && has(oldObject.metadata.labels) &&\n  " +
					"'tenancy.know-me.tools/tenant' in oldObject.metadata.labels\n  " +
					"? oldObject.metadata.labels['tenancy.know-me.tools/tenant'] : ''"},
				{Name: "oldUID", Expression: guardOldUIDExpression},
			},
			Validations: []admissionregistrationv1.Validation{
				{Expression: "variables.isDelete || variables.isOperator"},
				{Expression: "!variables.isDelete || !variables.isOperator ||\n(variables.oldT != '' && variables.oldUID != '' &&\n" +
					"oldObject.metadata.name == 'tenant-' + variables.oldT)\n"},
			},
		},
	}
}

func namespaceGuardBinding() *admissionregistrationv1.ValidatingAdmissionPolicyBinding {
	return &admissionregistrationv1.ValidatingAdmissionPolicyBinding{
		ObjectMeta: metav1.ObjectMeta{Name: NamespaceIdentityPolicy},
		Spec: admissionregistrationv1.ValidatingAdmissionPolicyBindingSpec{
			PolicyName:        NamespaceIdentityPolicy,
			ValidationActions: []admissionregistrationv1.ValidationAction{admissionregistrationv1.Deny},
		},
	}
}

// namespaceGuardFixtures are installed in every delete harness.
func namespaceGuardFixtures() []client.Object {
	return []client.Object{namespaceGuardPolicy(), namespaceGuardBinding()}
}

func setPurgeAfterAnnotation(t *testing.T, h *deleteHarness, value string) {
	t.Helper()

	tenant := h.tenant()
	tenant.Annotations[tenancyv1alpha1.AnnotationPurgeAfter] = value
	require.NoError(t, h.c.Update(context.Background(), tenant))
}

// The grace clock rule (threat model L5), as a pure function.
func TestPurgeAfterFor(t *testing.T) {
	const grace = time.Hour

	deleted := time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)
	floor := deleted.Add(grace)
	recorded := &metav1.Time{Time: floor.Add(5 * time.Second)}
	rfc := func(t time.Time) string { return t.Format(time.RFC3339) }

	tests := []struct {
		name       string
		recorded   *metav1.Time
		annotation string
		now        time.Time
		want       time.Time
	}{
		{name: "first quiesce", now: deleted, want: floor},
		{name: "first quiesce long after deletion (upgrade)", now: deleted.Add(30 * 24 * time.Hour), want: deleted.Add(30*24*time.Hour + grace)},
		{name: "pre-deletion past annotation ignored", annotation: rfc(deleted.Add(-time.Hour)), now: deleted, want: floor},
		{name: "pre-deletion future annotation ignored", annotation: rfc(deleted.Add(100 * grace)), now: deleted, want: floor},
		{name: "recorded kept", recorded: recorded, annotation: rfc(recorded.Time), now: floor, want: recorded.Time},
		{name: "annotation patched to the past", recorded: recorded, annotation: rfc(deleted), now: deleted, want: recorded.Time},
		{name: "annotation older than deletion", recorded: recorded, annotation: rfc(deleted.Add(-time.Minute)), now: deleted, want: recorded.Time},
		{name: "later annotation extends", recorded: recorded, annotation: rfc(floor.Add(grace)), now: deleted, want: floor.Add(grace)},
		{name: "unparseable annotation ignored", recorded: recorded, annotation: "soon", now: deleted, want: recorded.Time},
		{name: "recorded below floor raised", recorded: &metav1.Time{Time: deleted}, annotation: rfc(deleted), now: deleted, want: floor},
		{name: "sub-second rounded up", now: deleted.Add(1500 * time.Millisecond), want: floor.Add(2 * time.Second)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := purgeAfterFor(deleted, tt.recorded, tt.annotation, tt.now, grace)
			require.True(t, tt.want.Equal(got), "got %s, want %s", got, tt.want)
			require.False(t, got.Before(floor), "never before deletionTimestamp + grace")
		})
	}
}

// Threat model L5: a purge-after annotation in the past, present before
// the Tenant was deleted (a re-applied manifest captured during an earlier
// grace period), is ignored and overwritten: the deletion still gets the
// full grace period.
func TestDeletePreDeletionPastAnnotationIgnored(t *testing.T) {
	h := newDeleteHarness(t, newTenant("alpha"))

	tenant := h.tenant()
	tenant.Annotations = map[string]string{
		tenancyv1alpha1.AnnotationPurgeAfter: h.clock.Now().Add(-24 * time.Hour).Format(time.RFC3339),
	}
	require.NoError(t, h.c.Update(context.Background(), tenant))
	h.delete()

	res, err := h.reconcile()
	require.NoError(t, err)
	require.Equal(t, testGrace, res.RequeueAfter)

	tenant = h.tenant()
	requireCondition(t, tenant, tenancyv1alpha1.ConditionDeleting, metav1.ConditionTrue, tenancyv1alpha1.ReasonGracePeriod)
	require.Equal(t, h.clock.Now().Add(testGrace).Format(time.RFC3339), tenant.Annotations[tenancyv1alpha1.AnnotationPurgeAfter])
	require.Empty(t, h.fp.Drops(), "nothing purged")
	require.True(t, h.namespaceExists())
	require.True(t, h.allocated())
}

// Threat model L5: patching the annotation to the past during the grace
// period never shortens it; the recorded value is restored.
func TestDeleteAnnotationPatchedToPastDuringGrace(t *testing.T) {
	h := newDeleteHarness(t, newTenant("alpha"))
	h.delete()

	_, err := h.reconcile()
	require.NoError(t, err)

	recorded := h.tenant().Annotations[tenancyv1alpha1.AnnotationPurgeAfter]

	h.clock.Advance(time.Minute)
	setPurgeAfterAnnotation(t, h, h.clock.Now().Add(-time.Hour).Format(time.RFC3339))

	res, err := h.reconcile()
	require.NoError(t, err)
	require.Equal(t, testGrace-time.Minute, res.RequeueAfter)

	tenant := h.tenant()
	requireCondition(t, tenant, tenancyv1alpha1.ConditionDeleting, metav1.ConditionTrue, tenancyv1alpha1.ReasonGracePeriod)
	require.Equal(t, recorded, tenant.Annotations[tenancyv1alpha1.AnnotationPurgeAfter], "restored")
	require.Equal(t, recorded, tenant.Status.PurgeAfter.UTC().Format(time.RFC3339))
	require.Empty(t, h.fp.Drops())
	require.True(t, h.namespaceExists())
}

// Threat model L5: an operator may extend the grace period by patching the
// annotation to a later time; the extension is honoured and recorded, so
// patching it back does not undo it.
func TestDeleteLaterAnnotationExtendsGrace(t *testing.T) {
	h := newDeleteHarness(t, newTenant("alpha"))
	h.delete()

	_, err := h.reconcile()
	require.NoError(t, err)

	original := h.tenant().Annotations[tenancyv1alpha1.AnnotationPurgeAfter]
	extended := h.clock.Now().Add(3 * testGrace)
	setPurgeAfterAnnotation(t, h, extended.Format(time.RFC3339))

	res, err := h.reconcile()
	require.NoError(t, err)
	require.Equal(t, 3*testGrace, res.RequeueAfter)
	require.True(t, extended.Equal(h.tenant().Status.PurgeAfter.Time), "the extension is recorded")

	setPurgeAfterAnnotation(t, h, original)
	h.clock.Advance(2 * testGrace)

	res, err = h.reconcile()
	require.NoError(t, err)
	require.Equal(t, testGrace, res.RequeueAfter, "a recorded extension is not undone")
	require.Empty(t, h.fp.Drops())

	h.clock.Advance(testGrace)
	h.purgeToCompletion()
}

// Threat model L2: the purge deletes the namespace only while the
// namespace identity policy and its binding are installed and enforcing.
// Otherwise step 2 fails closed (PurgeFailed), the namespace is kept and
// nothing is released; once the guard is restored the purge completes.
func TestDeletePurgeRequiresNamespaceGuard(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(t *testing.T, h *deleteHarness)
		want   string
	}{
		{
			name: "policy missing",
			mutate: func(t *testing.T, h *deleteHarness) {
				t.Helper()
				require.NoError(t, h.c.Delete(context.Background(), namespaceGuardPolicy()))
			},
			want: "ValidatingAdmissionPolicy tenant-namespace-identity not found",
		},
		{
			name: "binding missing",
			mutate: func(t *testing.T, h *deleteHarness) {
				t.Helper()
				require.NoError(t, h.c.Delete(context.Background(), namespaceGuardBinding()))
			},
			want: "ValidatingAdmissionPolicyBinding tenant-namespace-identity not found",
		},
		{
			name: "binding warns only",
			mutate: func(t *testing.T, h *deleteHarness) {
				t.Helper()
				updateGuard(t, h, &admissionregistrationv1.ValidatingAdmissionPolicyBinding{}, func(o client.Object) {
					o.(*admissionregistrationv1.ValidatingAdmissionPolicyBinding).Spec.ValidationActions = []admissionregistrationv1.ValidationAction{admissionregistrationv1.Warn, admissionregistrationv1.Audit}
				})
			},
			want: "must use validationActions Deny",
		},
		{
			name: "policy fails open",
			mutate: func(t *testing.T, h *deleteHarness) {
				t.Helper()
				updateGuard(t, h, &admissionregistrationv1.ValidatingAdmissionPolicy{}, func(o client.Object) {
					o.(*admissionregistrationv1.ValidatingAdmissionPolicy).Spec.FailurePolicy = ptr.To(admissionregistrationv1.Ignore)
				})
			},
			want: "must have failurePolicy Fail",
		},
		{
			name: "policy no longer matches DELETE",
			mutate: func(t *testing.T, h *deleteHarness) {
				t.Helper()
				updateGuard(t, h, &admissionregistrationv1.ValidatingAdmissionPolicy{}, func(o client.Object) {
					rules := o.(*admissionregistrationv1.ValidatingAdmissionPolicy).Spec.MatchConstraints.ResourceRules
					rules[0].Operations = []admissionregistrationv1.OperationType{admissionregistrationv1.Create}
				})
			},
			want: "must match DELETE of core v1 namespaces",
		},
		{
			name: "rule narrowed to another API group",
			mutate: mutatePolicy(func(p *admissionregistrationv1.ValidatingAdmissionPolicy) {
				p.Spec.MatchConstraints.ResourceRules[0].APIGroups = []string{"apps"}
			}),
			want: "must match DELETE of core v1 namespaces",
		},
		{
			name: "rule narrowed to another API version",
			mutate: mutatePolicy(func(p *admissionregistrationv1.ValidatingAdmissionPolicy) {
				p.Spec.MatchConstraints.ResourceRules[0].APIVersions = []string{"v1beta1"}
			}),
			want: "must match DELETE of core v1 namespaces",
		},
		{
			name: "rule narrowed to namespaced scope",
			mutate: mutatePolicy(func(p *admissionregistrationv1.ValidatingAdmissionPolicy) {
				p.Spec.MatchConstraints.ResourceRules[0].Scope = ptr.To(admissionregistrationv1.NamespacedScope)
			}),
			want: "must match DELETE of core v1 namespaces",
		},
		{
			name: "rule narrowed by resourceNames",
			mutate: mutatePolicy(func(p *admissionregistrationv1.ValidatingAdmissionPolicy) {
				p.Spec.MatchConstraints.ResourceRules[0].ResourceNames = []string{"tenant-fake"}
			}),
			want: "must match DELETE of core v1 namespaces",
		},
		{
			name: "policy has matchConditions",
			mutate: mutatePolicy(func(p *admissionregistrationv1.ValidatingAdmissionPolicy) {
				p.Spec.MatchConditions = []admissionregistrationv1.MatchCondition{{Name: "skip", Expression: "false"}}
			}),
			want: "must not have matchConditions",
		},
		{
			name: "policy excludes resources",
			mutate: mutatePolicy(func(p *admissionregistrationv1.ValidatingAdmissionPolicy) {
				p.Spec.MatchConstraints.ExcludeResourceRules = p.Spec.MatchConstraints.ResourceRules
			}),
			want: "must not have matchConstraints.excludeResourceRules",
		},
		{
			name: "policy namespace selector",
			mutate: mutatePolicy(func(p *admissionregistrationv1.ValidatingAdmissionPolicy) {
				p.Spec.MatchConstraints.NamespaceSelector = &metav1.LabelSelector{MatchLabels: map[string]string{"guarded": "yes"}}
			}),
			want: "must not have a matchConstraints.namespaceSelector",
		},
		{
			name: "policy object selector",
			mutate: mutatePolicy(func(p *admissionregistrationv1.ValidatingAdmissionPolicy) {
				p.Spec.MatchConstraints.ObjectSelector = &metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{
					{Key: "guarded", Operator: metav1.LabelSelectorOpExists},
				}}
			}),
			want: "must not have a matchConstraints.objectSelector",
		},
		{
			name: "rule 5 removed",
			mutate: mutatePolicy(func(p *admissionregistrationv1.ValidatingAdmissionPolicy) {
				p.Spec.Validations = p.Spec.Validations[:1]
			}),
			want: "must keep the rule-5 validation",
		},
		{
			name: "rule 5 weakened",
			mutate: mutatePolicy(func(p *admissionregistrationv1.ValidatingAdmissionPolicy) {
				p.Spec.Validations[1].Expression = guardRule5Expression + " || true"
			}),
			want: "must keep the rule-5 validation",
		},
		{
			name: "rule 5 variable rewritten",
			mutate: mutatePolicy(func(p *admissionregistrationv1.ValidatingAdmissionPolicy) {
				p.Spec.Variables[2].Expression = "'alpha'"
			}),
			want: "variable oldT, read by rule 5",
		},
		{
			name: "binding takes params",
			mutate: func(t *testing.T, h *deleteHarness) {
				t.Helper()
				updateGuard(t, h, &admissionregistrationv1.ValidatingAdmissionPolicyBinding{}, func(o client.Object) {
					o.(*admissionregistrationv1.ValidatingAdmissionPolicyBinding).Spec.ParamRef = &admissionregistrationv1.ParamRef{Name: "params"}
				})
			},
			want: "must not set paramRef",
		},
		{
			name: "binding narrowed",
			mutate: func(t *testing.T, h *deleteHarness) {
				t.Helper()
				updateGuard(t, h, &admissionregistrationv1.ValidatingAdmissionPolicyBinding{}, func(o client.Object) {
					o.(*admissionregistrationv1.ValidatingAdmissionPolicyBinding).Spec.MatchResources = &admissionregistrationv1.MatchResources{NamespaceSelector: &metav1.LabelSelector{}}
				})
			},
			want: "must not narrow matchResources",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newDeleteHarness(t, newTenant("alpha"))
			h.delete()

			_, err := h.reconcile()
			require.NoError(t, err)

			tt.mutate(t, h)
			h.clock.Advance(testGrace)

			for range 2 {
				_, err = h.reconcile()
				require.ErrorIs(t, err, errNamespaceGuardNotEnforced)
			}

			tenant := h.tenant()
			cond := deletingCondition(t, tenant)
			require.Equal(t, tenancyv1alpha1.ReasonPurgeFailed, cond.Reason)
			// R-04: checked before step 1, so nothing irreversible ran.
			require.Contains(t, cond.Message, "purge step 1 (namespace delete guard")
			require.Contains(t, cond.Message, "namespace delete guard is not enforced")
			require.Contains(t, cond.Message, tt.want)
			require.Empty(t, h.fp.Drops(), "the database is not dropped while the guard is broken")
			require.True(t, controllerutil.ContainsFinalizer(tenant, tenancyv1alpha1.DeletionGuardFinalizer))
			require.True(t, h.namespaceExists(), "no namespace delete without the guard")
			require.True(t, h.allocated(), "no release")
			require.Zero(t, h.rel.Releases())

			restoreGuard(t, h)
			h.purgeToCompletion()
			require.False(t, h.namespaceExists())
			require.False(t, h.allocated())
		})
	}
}

// mutatePolicy returns a guard mutation that edits the stored policy.
func mutatePolicy(edit func(*admissionregistrationv1.ValidatingAdmissionPolicy)) func(t *testing.T, h *deleteHarness) {
	return func(t *testing.T, h *deleteHarness) {
		t.Helper()
		updateGuard(t, h, &admissionregistrationv1.ValidatingAdmissionPolicy{}, func(o client.Object) {
			edit(o.(*admissionregistrationv1.ValidatingAdmissionPolicy))
		})
	}
}

// Security review R-03: the shipped shape passes; a policy whose rule 5
// differs only in whitespace passes; and the startup check reports the
// same errors as the purge.
func TestCheckNamespaceDeleteGuard(t *testing.T) {
	ctx := context.Background()

	c := newFakeClient(t, namespaceGuardFixtures()...)
	require.NoError(t, CheckNamespaceDeleteGuard(ctx, c))

	policy := namespaceGuardPolicy()
	policy.Spec.Validations[1].Expression = "  " + guardRule5Expression + "  "
	policy.Spec.MatchConstraints.NamespaceSelector, policy.Spec.MatchConstraints.ObjectSelector = nil, nil
	require.NoError(t, policyEnforcesNamespaceDelete(policy), "whitespace and nil selectors are accepted")

	wild := namespaceGuardPolicy()
	wild.Spec.MatchConstraints.ResourceRules[0].APIGroups = []string{"*"}
	wild.Spec.MatchConstraints.ResourceRules[0].APIVersions = []string{"*"}
	wild.Spec.MatchConstraints.ResourceRules[0].Operations = []admissionregistrationv1.OperationType{admissionregistrationv1.OperationAll}
	wild.Spec.MatchConstraints.ResourceRules[0].Scope = ptr.To(admissionregistrationv1.ClusterScope)
	require.NoError(t, policyEnforcesNamespaceDelete(wild), "wildcards and cluster scope cover core v1 namespaces")

	err := CheckNamespaceDeleteGuard(ctx, newFakeClient(t, namespaceGuardBinding()))
	require.ErrorIs(t, err, errNamespaceGuardNotEnforced)
	require.ErrorContains(t, err, "ValidatingAdmissionPolicy tenant-namespace-identity not found")
}

func updateGuard(t *testing.T, h *deleteHarness, obj client.Object, mutate func(client.Object)) {
	t.Helper()

	ctx := context.Background()
	require.NoError(t, h.c.Get(ctx, types.NamespacedName{Name: NamespaceIdentityPolicy}, obj))
	mutate(obj)
	require.NoError(t, h.c.Update(ctx, obj))
}

// restoreGuard reinstalls the shipped policy and binding.
func restoreGuard(t *testing.T, h *deleteHarness) {
	t.Helper()

	ctx := context.Background()

	for _, want := range namespaceGuardFixtures() {
		current := want.DeepCopyObject().(client.Object)

		err := h.c.Get(ctx, types.NamespacedName{Name: NamespaceIdentityPolicy}, current)
		if err != nil {
			require.NoError(t, h.c.Create(ctx, want))

			continue
		}

		want.SetResourceVersion(current.GetResourceVersion())
		require.NoError(t, h.c.Update(ctx, want))
	}
}

// loginDisablingProvisioner adds DisableLogin to the fake provisioner.
type loginDisablingProvisioner struct {
	*fakeProvisioner

	mu    sync.Mutex
	err   error
	calls []provisionCall
}

func (p *loginDisablingProvisioner) factory(admin pgprovision.AdminConfig, limit int) DatabaseProvisioner {
	_ = p.fakeProvisioner.factory(admin, limit)

	return p
}

func (p *loginDisablingProvisioner) DisableLogin(_ context.Context, name, ownerUID string) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.calls = append(p.calls, provisionCall{name: name, ownerUID: ownerUID})

	return p.err == nil, p.err
}

func (p *loginDisablingProvisioner) set(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.err = err
}

func (p *loginDisablingProvisioner) Calls() []provisionCall {
	p.mu.Lock()
	defer p.mu.Unlock()

	return append([]provisionCall(nil), p.calls...)
}

// Threat model L6: quiesce sets the tenant role NOLOGIN for the role
// stamped with this Tenant's UID, without dropping anything.
func TestDeleteQuiesceDisablesRoleLogin(t *testing.T) {
	h := newDeleteHarness(t, newTenant("alpha"))
	lp := &loginDisablingProvisioner{fakeProvisioner: h.fp}
	h.r.NewProvisioner = lp.factory

	h.delete()

	res, err := h.reconcile()
	require.NoError(t, err)
	require.Equal(t, testGrace, res.RequeueAfter)

	calls := lp.Calls()
	require.NotEmpty(t, calls)
	require.Equal(t, provisionCall{name: "hs_alpha", ownerUID: string(testTenantUID("alpha"))}, calls[0])
	require.Empty(t, h.fp.Drops(), "the database and role are kept during the grace period")
}

// Threat model L6: a NOLOGIN failure is logged and retried within a
// minute; it never blocks the quiesce.
func TestDeleteLoginDisableFailureDoesNotBlockQuiesce(t *testing.T) {
	h := newDeleteHarness(t, newTenant("alpha"))
	lp := &loginDisablingProvisioner{fakeProvisioner: h.fp}
	lp.set(errors.New("postgres unreachable"))
	h.r.NewProvisioner = lp.factory

	h.delete()

	res, err := h.reconcile()
	require.NoError(t, err)
	require.Equal(t, loginRetryRequeue, res.RequeueAfter, "retried well before purge-after")
	requireCondition(t, h.tenant(), tenancyv1alpha1.ConditionDeleting, metav1.ConditionTrue, tenancyv1alpha1.ReasonGracePeriod)

	lp.set(nil)

	res, err = h.reconcile()
	require.NoError(t, err)
	require.Equal(t, testGrace, res.RequeueAfter)
	require.Len(t, lp.Calls(), 2)
}

// Threat model L7: once the namespace is gone, a ledger that vanished
// while the Tenant's status still lists its prefixes fails step 3 rather
// than reading as "already released"; the finalizer is kept.
func TestDeleteMissingLedgerFailsRelease(t *testing.T) {
	h := newDeleteHarness(t, newTenant("alpha"))
	require.NotEmpty(t, h.tenant().Status.IPv4Prefix)

	h.delete()

	_, err := h.reconcile()
	require.NoError(t, err)

	ledger := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: fakeLedgerKey.Namespace, Name: fakeLedgerKey.Name}}
	require.NoError(t, h.c.Delete(context.Background(), ledger))

	h.clock.Advance(testGrace)

	for range 3 {
		_, err = h.reconcile()
	}

	require.Error(t, err)
	require.Contains(t, err.Error(), "purge step 3")

	tenant := h.tenant()
	cond := deletingCondition(t, tenant)
	require.Equal(t, tenancyv1alpha1.ReasonPurgeFailed, cond.Reason)
	require.Contains(t, cond.Message, "address ledger is missing")
	require.True(t, controllerutil.ContainsFinalizer(tenant, tenancyv1alpha1.DeletionGuardFinalizer))
	require.False(t, h.namespaceExists(), "steps 1 and 2 completed")
	require.Zero(t, h.rel.Releases())
}

// Security review R-05a: with a prefix quarantine configured, a tenant
// allocation deleted from the ledger by hand (no quarantine record for the
// prefixes the status lists) is not mistaken for a release: step 3 fails
// with "allocation missing without quarantine" and the finalizer is kept.
// Once a matching record exists the purge completes.
func TestDeleteAllocationMissingWithoutQuarantineFails(t *testing.T) {
	h := newDeleteHarness(t, newTenant("alpha"))
	h.r.Lifecycle.PrefixQuarantine = time.Hour

	status := h.tenant().Status
	require.NotEmpty(t, status.IPv4Prefix)

	h.delete()

	_, err := h.reconcile()
	require.NoError(t, err)

	ctx := context.Background()
	ledger := &corev1.ConfigMap{}
	require.NoError(t, h.c.Get(ctx, fakeLedgerKey, ledger))
	delete(ledger.Data, h.name)
	require.NoError(t, h.c.Update(ctx, ledger))
	require.False(t, h.allocated(), "positive control: the allocation key is gone")

	h.clock.Advance(testGrace)

	for range 3 {
		_, err = h.reconcile()
	}

	require.Error(t, err)
	require.Contains(t, err.Error(), "purge step 3")

	tenant := h.tenant()
	cond := deletingCondition(t, tenant)
	require.Equal(t, tenancyv1alpha1.ReasonPurgeFailed, cond.Reason)
	require.Contains(t, cond.Message, "allocation missing without quarantine")
	require.True(t, controllerutil.ContainsFinalizer(tenant, tenancyv1alpha1.DeletionGuardFinalizer))
	require.Zero(t, h.rel.Releases())

	// A record for other prefixes does not count; one for these does.
	require.Error(t, checkReleasedWith(t, h, ipam.QuarantineRecord{Tenant: h.name}))
	require.NoError(t, checkReleasedWith(t, h, ipam.QuarantineRecord{
		Tenant: h.name,
		IPv4:   netip.MustParsePrefix(status.IPv4Prefix),
		IPv6:   netip.MustParsePrefix(status.IPv6Prefix),
	}))
}

// Without a configured quarantine (0: released prefixes are reusable at
// once) a missing allocation is not checked against records.
func TestDeleteAllocationMissingWithoutQuarantineConfigured(t *testing.T) {
	h := newDeleteHarness(t, newTenant("alpha"))
	h.r.Lifecycle.PrefixQuarantine = 0

	require.NoError(t, h.r.checkReleased(context.Background(), &recordsReleaser{PrefixReleaser: h.rel}, h.tenant()))
}

// A purge resumed after its own Release (for example a conflict at step 4)
// finds the record that Release wrote and passes step 3 again.
func TestDeleteResumedPurgeFindsOwnQuarantineRecord(t *testing.T) {
	h := newDeleteHarness(t, newTenant("alpha"))
	h.r.Lifecycle.PrefixQuarantine = time.Hour

	ctx := context.Background()
	require.NoError(t, h.r.Allocator.Release(ctx, h.name))
	require.False(t, h.allocated())
	require.NoError(t, h.r.checkReleased(ctx, h.rel, h.tenant()))
}

// recordsReleaser answers Quarantined with records and delegates the rest.
type recordsReleaser struct {
	PrefixReleaser

	records []ipam.QuarantineRecord
}

func (r *recordsReleaser) Quarantined(context.Context) ([]ipam.QuarantineRecord, error) {
	return r.records, nil
}

func checkReleasedWith(t *testing.T, h *deleteHarness, rec ipam.QuarantineRecord) error {
	t.Helper()

	return h.r.checkReleased(context.Background(), &recordsReleaser{PrefixReleaser: h.rel, records: []ipam.QuarantineRecord{rec}}, h.tenant())
}

// Threat model L3: a database dropped through its owner role's stamp is
// recorded in a Warning event (a tamper indicator), and the purge
// completes.
func TestDeleteDatabaseAttributedByRoleRecorded(t *testing.T) {
	h := newDeleteHarness(t, newTenant("alpha"))
	h.fp.setDrop(pgprovision.DropResult{DatabaseDropped: true, RoleDropped: true, DatabaseAttributedByRole: true}, nil)
	h.delete()

	_, err := h.reconcile()
	require.NoError(t, err)

	h.clock.Advance(testGrace)
	h.purgeToCompletion()

	events := h.events(eventReasonDatabaseStampMissing)
	require.NotEmpty(t, events)
	require.Equal(t, corev1.EventTypeWarning, events[0].Type)
	require.Contains(t, events[0].Message, "hs_alpha")
}

// L2's RBAC: the operator may read exactly the namespace identity policy
// and its binding, and nothing else in admissionregistration.k8s.io.
func TestOperatorClusterRoleReadsOnlyNamespaceGuard(t *testing.T) {
	roles := loadGeneratedRoles(t, "role.yaml")

	cr, ok := roles.clusterRoles["controlplane-operator"]
	require.True(t, ok)

	found := map[string]bool{}

	for _, rule := range cr.Rules {
		for _, group := range rule.APIGroups {
			if group != admissionregistrationv1.GroupName {
				continue
			}

			for _, resource := range rule.Resources {
				require.Contains(t, []string{"validatingadmissionpolicies", "validatingadmissionpolicybindings"}, resource)
				require.Equal(t, []string{"get"}, rule.Verbs, resource)
				require.Equal(t, []string{NamespaceIdentityPolicy}, rule.ResourceNames, resource)
				found[resource] = true
			}
		}
	}

	require.True(t, found["validatingadmissionpolicies"], "policy get granted")
	require.True(t, found["validatingadmissionpolicybindings"], "binding get granted")
}
