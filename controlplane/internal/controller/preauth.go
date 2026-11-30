package controller

import (
	"context"
	"errors"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/headscaleapi"
)

// PreAuthKeySecretName is the Secret in tenant-<name> holding the tenant
// user's pre-auth key; status.preAuthKeySecret names it.
//
//nolint:gosec // G101: Secret, key and annotation names, not credentials.
const (
	PreAuthKeySecretName = "tenant-preauth"
	// PreAuthKeySecretKey holds the pre-auth key.
	PreAuthKeySecretKey = "preauth-key"
	// LoginServerSecretKey holds the server URL to pass to
	// `tailscale up --login-server` (not secret; kept with the key for
	// convenience).
	LoginServerSecretKey = "login-server"

	// AnnotationPreAuthKeyID is the instance's ID of the stored key, used to
	// look it up (listings never return key values).
	AnnotationPreAuthKeyID = "tenancy.know-me.tools/preauth-key-id"
	// AnnotationPreAuthKeyExpires is the key's expiration (RFC 3339).
	AnnotationPreAuthKeyExpires = "tenancy.know-me.tools/preauth-key-expires"
)

// preAuthDecision is the outcome of the rotation rule.
type preAuthDecision struct {
	mint   bool
	reason string
}

// decidePreAuthKey applies the rotation rule to the stored Secret:
//
//  1. no Secret, no key value or no key ID annotation: mint (nothing to
//     verify);
//  2. the instance does not know the ID (deleted, or its database was
//     replaced): mint;
//  3. the key has been used: keep it, even once it has expired;
//  4. the key expired unused: mint (one new key per expiry);
//  5. otherwise keep it.
//
// A used key is not replaced: the key is single-use by design, the spec
// requires reconciles (including after an operator restart) to create no
// additional pre-auth keys, and further clients get keys minted with the
// tenant's admin key. An expired unused key is replaced (operator decision
// 2026-11-11) so a Ready tenant that has not joined a node yet always holds
// a key that can still join one. A failed listing is an error and
// never triggers a mint.
func (r *TenantReconciler) decidePreAuthKey(ctx context.Context, api *headscaleapi.Client, secret *corev1.Secret) (preAuthDecision, error) {
	if secret == nil {
		return preAuthDecision{mint: true, reason: "no pre-auth key Secret"}, nil
	}

	id := secret.Annotations[AnnotationPreAuthKeyID]
	if len(secret.Data[PreAuthKeySecretKey]) == 0 || id == "" {
		return preAuthDecision{mint: true, reason: "pre-auth key Secret has no key or key ID"}, nil
	}

	key, found, err := api.FindPreAuthKey(ctx, id)
	switch {
	case err != nil:
		return preAuthDecision{}, err
	case !found:
		return preAuthDecision{mint: true, reason: "the instance no longer knows the stored pre-auth key"}, nil
	// Used is checked before Expired: a consumed key stays past its expiry
	// (spec "Idempotent reconcile"); only an expired unused key is
	// replaced, once per expiry.
	case key.Used:
		return preAuthDecision{reason: "the stored single-use pre-auth key has been used; mint more with the admin key"}, nil
	case key.Expired(r.now()):
		return preAuthDecision{mint: true, reason: "the stored pre-auth key expired unused"}, nil
	}

	return preAuthDecision{reason: preAuthKeyValid}, nil
}

// preAuthKeyValid describes a stored key that is usable, including one just
// minted, so a converged tenant's condition message is the same on the
// minting reconcile and every later one (no status rewrite).
const preAuthKeyValid = "stored pre-auth key is valid"

// ensurePreAuthKey ensures the tenant user (named like the tenant) exists
// and that Secret tenant-preauth holds a pre-auth key according to
// decidePreAuthKey. Status records only the Secret name.
func (r *TenantReconciler) ensurePreAuthKey(ctx context.Context, tenant *tenancyv1alpha1.Tenant) stageResult {
	ids := r.identifiers(tenant.Name)
	namespace := ids.Namespace

	_, adminKey, res := r.readSecretValue(ctx, namespace, AdminKeySecretName, AdminKeySecretKey)
	if !res.ok {
		return res
	}

	if adminKey == "" {
		// AdminKeyReady ran first in this reconcile; the Secret vanished since.
		return stageResult{
			reason:       tenancyv1alpha1.ReasonPending,
			message:      fmt.Sprintf("Secret %s/%s has no admin key yet", namespace, AdminKeySecretName),
			requeueAfter: instanceProgressRequeue,
		}
	}

	api, err := r.apiClient(namespace, adminKey)
	if err != nil {
		return instanceUnreachable(err)
	}

	user, created, err := api.EnsureUser(ctx, tenant.Name)
	if err != nil {
		return preAuthFailure("ensure user "+tenant.Name, err)
	}

	if created {
		logf.FromContext(ctx).Info("created tenant user", "namespace", namespace, "user", user.Name)
	}

	existing, _, res := r.readSecretValue(ctx, namespace, PreAuthKeySecretName, PreAuthKeySecretKey)
	if !res.ok {
		return res
	}

	decision, err := r.decidePreAuthKey(ctx, api, existing)
	if err != nil {
		return preAuthFailure("look up stored pre-auth key", err)
	}

	if decision.mint {
		if res := r.mintPreAuthKey(ctx, api, tenant, ids.Hostname, namespace, user.ID, existing); !res.ok {
			return res
		}

		logf.FromContext(ctx).Info("minted tenant pre-auth key", "namespace", namespace,
			"secret", PreAuthKeySecretName, "why", decision.reason)
	}

	tenant.Status.PreAuthKeySecret = PreAuthKeySecretName

	state := decision.reason
	if decision.mint {
		state = preAuthKeyValid
	}

	message := fmt.Sprintf("user %q; pre-auth key in Secret %s/%s (%s)", user.Name, namespace, PreAuthKeySecretName, state)

	return succeeded(message)
}

func (r *TenantReconciler) mintPreAuthKey(
	ctx context.Context,
	api *headscaleapi.Client,
	tenant *tenancyv1alpha1.Tenant,
	hostname, namespace, userID string,
	existing *corev1.Secret,
) stageResult {
	lifetime := r.Instance.PreAuthKeyExpiration
	if lifetime <= 0 {
		lifetime = DefaultPreAuthKeyExpiration
	}

	key, err := api.CreatePreAuthKey(ctx, userID, r.now().Add(lifetime))
	if err != nil {
		return preAuthFailure("create pre-auth key", err)
	}

	annotations := map[string]string{AnnotationPreAuthKeyID: key.ID}
	if key.Expiration != nil {
		annotations[AnnotationPreAuthKeyExpires] = key.Expiration.UTC().Format(time.RFC3339)
	}

	desired := keySecret(namespace, tenant, PreAuthKeySecretName, map[string][]byte{
		PreAuthKeySecretKey:  []byte(key.Key),
		LoginServerSecretKey: []byte("https://" + hostname),
	}, annotations)

	// If this write fails the key is orphaned on the instance (single-use,
	// expiring) and the next reconcile mints another.
	return r.writeKeySecret(ctx, existing, desired)
}

func preAuthFailure(action string, err error) stageResult {
	if errors.Is(err, headscaleapi.ErrUnexpectedStatus) || errors.Is(err, headscaleapi.ErrMalformedResponse) ||
		errors.Is(err, headscaleapi.ErrUnauthorized) {
		return stageResult{
			reason:  tenancyv1alpha1.ReasonPreAuthKeyFailed,
			message: fmt.Sprintf("%s: %v", action, err),
			err:     fmt.Errorf("%s: %w", action, err),
		}
	}

	return instanceUnreachable(fmt.Errorf("%s: %w", action, err))
}
