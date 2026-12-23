package controller

import (
	"context"
	"errors"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/access"
	"github.com/juanfont/headscale/controlplane/internal/headscaleapi"
)

// Access rules (spec.access, tenant-instance "Access rules").
//
// The rules name people by email address, and the policy by the identity a
// person gets when they first sign in (package access says why). The policy
// is therefore compiled again whenever somebody new has joined, which the
// operator finds out by asking the instance every accessRecheck.
//
// Like sign-in, this is no stage: the shared relay denies a tenant that is
// not Ready, and a rule that cannot be applied must not disconnect everyone.
// The instance keeps its previous rules, and AccessRulesReady says so.

// accessRecheck bounds how long a person who has just joined waits for more
// than their own devices.
const accessRecheck = time.Minute

// Endings of the messages about rules that were not applied.
const (
	rulesUnchanged = "; whatever rules it had stay in force"
	noRulesInForce = "; it reports no rules in force, so every device may reach every other"
)

// reportAccess applies spec.access and writes AccessRulesReady. failed is
// the first stage that did not succeed, or nil.
func (r *TenantReconciler) reportAccess(ctx context.Context, tenant *tenancyv1alpha1.Tenant, failed *stage) {
	if tenant.Spec.Access == nil {
		if tenant.Spec.SignIn == nil {
			meta.RemoveStatusCondition(&tenant.Status.Conditions, tenancyv1alpha1.ConditionAccessRulesReady)

			return
		}

		r.setCondition(tenant, tenancyv1alpha1.ConditionAccessRulesReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonAccessUnrestricted,
			"every device in the tenant reaches every other, including those of everyone who signs in; set spec.access to limit it")

		return
	}

	switch {
	case isSuspended(tenant):
		r.setCondition(tenant, tenancyv1alpha1.ConditionAccessRulesReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonSuspended,
			"the rules are applied when the tenant resumes")
	// The rules need only the admin key, so a problem with the pre-auth key,
	// the last stage, does not hold back removing somebody's access.
	case failed != nil && failed.condition != tenancyv1alpha1.ConditionPreAuthKeyReady:
		r.setCondition(tenant, tenancyv1alpha1.ConditionAccessRulesReady, metav1.ConditionUnknown, tenancyv1alpha1.ReasonPending,
			"waiting for "+failed.condition)
	default:
		status, reason, message := r.applyAccess(ctx, tenant)
		r.setCondition(tenant, tenancyv1alpha1.ConditionAccessRulesReady, status, reason, message)
	}
}

// applyAccess compiles spec.access for the people who have joined and stores
// it on the instance if it differs from what is there.
func (r *TenantReconciler) applyAccess(ctx context.Context, tenant *tenancyv1alpha1.Tenant) (metav1.ConditionStatus, string, string) {
	log := logf.FromContext(ctx)
	namespace := r.identifiers(tenant.Name).Namespace

	_, adminKey, res := r.readSecretValue(ctx, namespace, AdminKeySecretName, AdminKeySecretKey)
	if !res.ok || adminKey == "" {
		return metav1.ConditionFalse, tenancyv1alpha1.ReasonPending, "waiting for the admin key" + rulesUnchanged
	}

	api, err := r.apiClient(namespace, adminKey)
	if err != nil {
		log.Error(err, "build client to apply access rules")

		return metav1.ConditionFalse, tenancyv1alpha1.ReasonInstanceUnreachable, "the instance has no usable address" + rulesUnchanged
	}

	// An instance without a policy answers with an error status.
	current, err := api.Policy(ctx)
	if err != nil && !errors.Is(err, headscaleapi.ErrUnexpectedStatus) {
		log.Error(err, "read the access rules in force")

		return metav1.ConditionFalse, tenancyv1alpha1.ReasonInstanceUnreachable, "the instance did not say which rules are in force" + rulesUnchanged
	}

	unchanged := rulesUnchanged
	if current == "" {
		unchanged = noRulesInForce
	}

	users, err := api.ListUsers(ctx)
	if err != nil {
		log.Error(err, "list users to apply access rules")

		return metav1.ConditionFalse, tenancyv1alpha1.ReasonInstanceUnreachable, "the instance did not list its users" + unchanged
	}

	compiled, err := access.Compile(accessRules(tenant), accessUsers(users))
	if err != nil {
		log.Error(err, "compile access rules")

		return metav1.ConditionFalse, tenancyv1alpha1.ReasonAccessRulesRefused, "the rules could not be compiled" + unchanged
	}

	// A policy that is not ours is replaced.
	if current != compiled.Policy {
		if err := api.SetPolicy(ctx, compiled.Policy); err != nil {
			log.Error(err, "apply access rules")

			return metav1.ConditionFalse, tenancyv1alpha1.ReasonAccessRulesRefused, "the instance did not accept the rules" + unchanged
		}

		log.Info("applied access rules", "peopleNotJoined", compiled.NotJoined)
	}

	return describeAccess(tenant.Name, compiled)
}

func describeAccess(tenant string, compiled access.Result) (metav1.ConditionStatus, string, string) {
	message := "each person reaches their own devices and what spec.access lists"
	if compiled.NotJoined > 0 {
		message += fmt.Sprintf("; people named there who have not signed in yet: %d", compiled.NotJoined)
	}

	if compiled.TenantUserAmbiguous {
		return metav1.ConditionFalse, tenancyv1alpha1.ReasonTenantUserAmbiguous,
			fmt.Sprintf("shares of the tenant's own devices are off, because the name %q does not belong to the tenant's user alone; otherwise %s", tenant, message)
	}

	return metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded, message
}

func accessRules(tenant *tenancyv1alpha1.Tenant) access.Rules {
	rules := access.Rules{TenantUser: tenant.Name, Administrators: tenant.Spec.Access.Administrators}
	for _, s := range tenant.Spec.Access.Shares {
		rules.Shares = append(rules.Shares, access.Share{People: s.People, DevicesOf: s.DevicesOf, TenantDevices: s.TenantDevices})
	}

	return rules
}

func accessUsers(users []headscaleapi.User) []access.User {
	out := make([]access.User, 0, len(users))
	for _, u := range users {
		out = append(out, access.User{Name: u.Name, Email: u.Email, ProviderID: u.ProviderID})
	}

	return out
}

// recheckAfter is how soon to look at a converged tenant again; 0 means only
// on events.
func recheckAfter(tenant *tenancyv1alpha1.Tenant) time.Duration {
	after := signInRequeue(tenant)
	if tenant.Spec.Access == nil || isSuspended(tenant) {
		return after
	}

	if after == 0 {
		return accessRecheck
	}

	return min(after, accessRecheck)
}
