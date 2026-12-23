package controller

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
)

// These tests cover tenant-instance "Access rules".

const (
	samIdentity  = defaultIssuer + "/sam-1"
	allowAllRule = `"dst":["*"]`
)

func newAccessFixture(t *testing.T) *signInFixture {
	t.Helper()

	f := newSignInFixture(t)
	f.update(t, func(tn *tenancyv1alpha1.Tenant) {
		tn.Spec.Access = &tenancyv1alpha1.AccessSpec{Administrators: []string{"sam@example.com"}}
	})

	return f
}

func TestSignInWithoutAccessRulesIsReported(t *testing.T) {
	f := newSignInFixture(t)
	tenant := f.reconcile(t)

	requireCondition(t, tenant, tenancyv1alpha1.ConditionAccessRulesReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonAccessUnrestricted)
	require.Contains(t, f.config(t), "mode: file")
	require.Empty(t, f.fakes.hs.Policy(alphaNS))

	f.update(t, func(tn *tenancyv1alpha1.Tenant) { tn.Spec.SignIn = nil })
	require.Nil(t, meta.FindStatusCondition(f.reconcile(t).Status.Conditions, tenancyv1alpha1.ConditionAccessRulesReady))
}

// An administrator gets access once they have joined, without a restart.
func TestAccessFollowsPeopleWhoJoin(t *testing.T) {
	f := newAccessFixture(t)
	tenant := f.reconcile(t)

	requireCondition(t, tenant, tenancyv1alpha1.ConditionAccessRulesReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
	require.Contains(t, f.config(t), "mode: database")
	require.Contains(t, f.fakes.hs.Policy(alphaNS), "autogroup:self")
	require.NotContains(t, f.fakes.hs.Policy(alphaNS), allowAllRule)

	template := f.template(t)

	f.fakes.hs.SignInUser(alphaNS, "sam", "sam@example.com", samIdentity)
	f.reconcile(t)
	require.Contains(t, f.fakes.hs.Policy(alphaNS), `{"src":["`+samIdentity+`@"],`+allowAllRule)

	f.update(t, func(tn *tenancyv1alpha1.Tenant) { tn.Spec.Access.Administrators = nil })
	f.reconcile(t)
	require.NotContains(t, f.fakes.hs.Policy(alphaNS), allowAllRule)
	require.Equal(t, template, f.template(t), "changing a rule must not restart the instance")
}

func TestAccessRulesSettleAndAreRestored(t *testing.T) {
	f := newAccessFixture(t)
	before := f.reconcile(t).ResourceVersion
	require.Equal(t, before, f.reconcile(t).ResourceVersion)
	require.Equal(t, 1, f.fakes.hs.Calls(alphaNS).SetPolicy)

	res, err := reconcileTenant(t, f.r, "alpha")
	require.NoError(t, err)
	require.Equal(t, accessRecheck, res.RequeueAfter)

	want := f.fakes.hs.Policy(alphaNS)
	f.fakes.hs.SetPolicy(alphaNS, "{}")
	f.reconcile(t)
	require.Equal(t, want, f.fakes.hs.Policy(alphaNS))
}

func TestRefusedAccessRulesKeepTenantReady(t *testing.T) {
	f := newAccessFixture(t)
	message := func(tenant *tenancyv1alpha1.Tenant) string {
		return meta.FindStatusCondition(tenant.Status.Conditions, tenancyv1alpha1.ConditionAccessRulesReady).Message
	}

	f.fakes.hs.SetFailPolicy(alphaNS, true)
	tenant := f.reconcile(t)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionAccessRulesReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonAccessRulesRefused)
	require.Contains(t, message(tenant), noRulesInForce)

	f.fakes.hs.SetFailPolicy(alphaNS, false)
	requireCondition(t, f.reconcile(t), tenancyv1alpha1.ConditionAccessRulesReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)

	f.fakes.hs.SetFailPolicy(alphaNS, true)
	f.fakes.hs.SignInUser(alphaNS, "sam", "sam@example.com", samIdentity)
	tenant = f.reconcile(t)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionAccessRulesReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonAccessRulesRefused)
	require.Contains(t, message(tenant), rulesUnchanged)
}

// Somebody who signs in under the tenant's name does not get its devices.
func TestTenantNameAsUsernameIsReported(t *testing.T) {
	f := newAccessFixture(t)
	f.update(t, func(tn *tenancyv1alpha1.Tenant) {
		tn.Spec.Access.Shares = []tenancyv1alpha1.AccessShare{{People: []string{"sam@example.com"}, TenantDevices: true}}
	})
	f.fakes.hs.SignInUser(alphaNS, "sam", "sam@example.com", samIdentity)
	f.reconcile(t)
	require.Contains(t, f.fakes.hs.Policy(alphaNS), `"alpha@"`)

	f.fakes.hs.SignInUser(alphaNS, "alpha", "mallory@example.com", defaultIssuer+"/m")
	requireCondition(t, f.reconcile(t), tenancyv1alpha1.ConditionAccessRulesReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonTenantUserAmbiguous)
	require.NotContains(t, f.fakes.hs.Policy(alphaNS), `"alpha@"`)
}

func TestAccessRulesWhileSuspendedOrFailing(t *testing.T) {
	f := newAccessFixture(t)
	f.reconcile(t)
	f.update(t, func(tn *tenancyv1alpha1.Tenant) { tn.Spec.Suspend = true })

	_, err := reconcileTenant(t, f.r, "alpha")
	require.NoError(t, err)
	requireCondition(t, getTenant(t, f.c, "alpha"), tenancyv1alpha1.ConditionAccessRulesReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonSuspended)

	f = newAccessFixture(t)
	f.r.Instance.Image = "not-pinned"

	_, _ = reconcileTenant(t, f.r, "alpha")
	requireCondition(t, getTenant(t, f.c, "alpha"), tenancyv1alpha1.ConditionAccessRulesReady, metav1.ConditionUnknown, tenancyv1alpha1.ReasonPending)
}

func TestAdmissionOfAccessRules(t *testing.T) {
	s := requireEnvSuite(t)

	for name, tt := range map[string]struct {
		access *tenancyv1alpha1.AccessSpec
		ok     bool
	}{
		"access-empty": {access: &tenancyv1alpha1.AccessSpec{}, ok: true},
		"access-full": {access: &tenancyv1alpha1.AccessSpec{
			Administrators: []string{"sam@example.com"},
			Shares:         []tenancyv1alpha1.AccessShare{{People: []string{"alex@example.com"}, TenantDevices: true}},
		}, ok: true},
		"access-nobody":  {access: &tenancyv1alpha1.AccessSpec{Shares: []tenancyv1alpha1.AccessShare{{TenantDevices: true}}}},
		"access-nothing": {access: &tenancyv1alpha1.AccessSpec{Shares: []tenancyv1alpha1.AccessShare{{People: []string{"alex@example.com"}}}}},
		"access-star":    {access: &tenancyv1alpha1.AccessSpec{Administrators: []string{"*"}}},
	} {
		t.Run(name, func(t *testing.T) {
			tenant := &tenancyv1alpha1.Tenant{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: tenancyv1alpha1.TenantSpec{Access: tt.access}}
			err := s.client.Create(context.Background(), tenant, client.DryRunAll)

			if tt.ok {
				require.NoError(t, err)
				require.NotNil(t, tenant.Spec.Access)

				return
			}

			require.True(t, apierrors.IsInvalid(err), "want Invalid, got %v", err)
		})
	}
}
