package controller

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/headscaleapi"
	"github.com/juanfont/headscale/controlplane/internal/hsconfig"
	"github.com/juanfont/headscale/controlplane/internal/signin"
	"github.com/juanfont/headscale/controlplane/internal/workload"
)

// Sign-in (spec.signIn, tenant-instance "Sign-in with an account").
//
// status.signIn is the setting the instance runs with; spec.signIn is the
// one asked for. They differ while a new service has not passed its check:
// the instance then keeps the previous one, without the people the new
// setting no longer names. Removing a person therefore never waits, and
// nobody is admitted early.
//
// The administrator's Secret headscale-oidc holds client secrets by key; the
// pod mounts headscale-signin, the operator's copy of the one in use.
//
// Nothing here fails a stage or changes Ready. The shared relay denies a
// tenant that is not Ready, so a sign-in service that is down or wrongly
// configured must not disconnect devices that have already joined. The
// result is reported on SignInReady alone.
//
// headscale contacts the service only while starting. An instance that
// started during an outage runs without sign-in, which shows as 404 on its
// callback address; once the service answers, the operator restarts it.

const (
	defaultClientSecretKey = "client_secret" //nolint:gosec // G101: a data key, not a credential.
	signInCallbackPath     = "/oidc/callback"

	// signInRecheck and signInRetry poll the service, which nothing else
	// would notice changing.
	signInRecheck = 5 * time.Minute
	signInRetry   = time.Minute

	signInProbeTimeout = 5 * time.Second

	// A restart briefly drops the tenant's control connections, so restarts
	// that do not help are spaced out: 10 minutes, doubling up to a day.
	signInRestartInterval    = 10 * time.Minute
	signInRestartMaxInterval = 24 * time.Hour
)

// SignInChecker checks a sign-in service; signin.Checker implements it. An
// error wraps signin.ErrUnavailable or signin.ErrUnusable.
type SignInChecker interface {
	Check(ctx context.Context, issuer string) error
}

// signInOutcome is what SignInReady will report, except that a ready
// setting still has to be seen working on the instance.
type signInOutcome struct {
	ready   bool
	reason  string
	message string
	// secret is the client secret of the setting in use, or nil to leave
	// the stored copy as it is.
	secret []byte
}

// resolveSignIn decides which setting the instance runs with, records it in
// status.signIn and returns what to report.
func (r *TenantReconciler) resolveSignIn(ctx context.Context, tenant *tenancyv1alpha1.Tenant) signInOutcome {
	spec := tenant.Spec.SignIn
	if spec == nil {
		tenant.Status.SignIn = nil

		return signInOutcome{}
	}

	active := tenant.Status.SignIn.DeepCopy()

	secret, err := r.signInSecret(ctx, r.identifiers(tenant.Name).Namespace)
	if err != nil {
		// The error's text can change on every try; status must not.
		logf.FromContext(ctx).Error(err, "read sign-in Secret")

		return r.keepSignIn(tenant, active, nil, tenancyv1alpha1.ReasonAPIError, "cannot read Secret "+workload.SignInSecretName)
	}

	var inUse []byte

	if active != nil {
		// Deleting the secret turns sign-in off.
		if inUse = signInSecretValue(secret, active.ClientSecretKey); inUse == nil {
			active = nil
		}
	}

	wanted := &tenancyv1alpha1.SignInStatus{
		Issuer:          cmp.Or(spec.Issuer, r.Instance.DefaultSignInIssuer),
		ClientID:        spec.ClientID,
		ClientSecretKey: cmp.Or(spec.ClientSecretKey, defaultClientSecretKey),
		AllowedEmails:   slices.Clone(spec.AllowedEmails),
		AllowedDomains:  slices.Clone(spec.AllowedDomains),
	}

	if wanted.Issuer == "" {
		return r.keepSignIn(tenant, active, inUse, tenancyv1alpha1.ReasonSignInNotConfigured,
			"spec.signIn names no issuer and the operator has no --default-sign-in-issuer")
	}

	wantedSecret := signInSecretValue(secret, wanted.ClientSecretKey)
	if wantedSecret == nil {
		return r.keepSignIn(tenant, active, inUse, tenancyv1alpha1.ReasonSignInSecretMissing,
			fmt.Sprintf("Secret %s has no value under key %s; create it with the client secret", workload.SignInSecretName, wanted.ClientSecretKey))
	}

	if sameSignInService(active, wanted) {
		wanted.RestartedAt, wanted.Restarts = active.RestartedAt, active.Restarts
		active = wanted
	}

	if err := r.signInChecker().Check(ctx, wanted.Issuer); err != nil {
		reason := tenancyv1alpha1.ReasonSignInServiceUnavailable
		if errors.Is(err, signin.ErrUnusable) {
			reason = tenancyv1alpha1.ReasonSignInServiceRefused
		}

		return r.keepSignIn(tenant, active, inUse, reason, err.Error())
	}

	if active != wanted {
		logf.FromContext(ctx).Info("sign-in service selected", "issuer", wanted.Issuer)
	}

	tenant.Status.SignIn = wanted

	return signInOutcome{
		ready:   true,
		reason:  tenancyv1alpha1.ReasonSucceeded,
		message: "people on the allowed list can join with an account of " + wanted.Issuer,
		secret:  wantedSecret,
	}
}

// keepSignIn leaves active in use, for the people the wanted setting still
// names, and reports why the wanted setting is not working.
func (r *TenantReconciler) keepSignIn(tenant *tenancyv1alpha1.Tenant, active *tenancyv1alpha1.SignInStatus, secret []byte, reason, message string) signInOutcome {
	active = restrictSignIn(active, tenant.Spec.SignIn)
	tenant.Status.SignIn = active

	if active == nil {
		message += "; sign-in is off"
	} else {
		message += "; the instance stays set to " + active.Issuer
	}

	return signInOutcome{reason: reason, message: message + ". Joined devices are not affected", secret: secret}
}

// restrictSignIn drops the people and domains spec no longer names. With
// nobody left, or the other kind of list, sign-in is off: an empty list
// would admit everyone.
func restrictSignIn(active *tenancyv1alpha1.SignInStatus, spec *tenancyv1alpha1.SignInSpec) *tenancyv1alpha1.SignInStatus {
	if active == nil {
		return nil
	}

	out := active.DeepCopy()
	out.AllowedEmails = intersect(active.AllowedEmails, spec.AllowedEmails)
	out.AllowedDomains = intersect(active.AllowedDomains, spec.AllowedDomains)

	if len(out.AllowedEmails)+len(out.AllowedDomains) == 0 {
		return nil
	}

	return out
}

func intersect(have, allowed []string) []string {
	return slices.DeleteFunc(slices.Clone(have), func(s string) bool { return !slices.Contains(allowed, s) })
}

func sameSignInService(a, b *tenancyv1alpha1.SignInStatus) bool {
	return a != nil && b != nil && a.Issuer == b.Issuer && a.ClientID == b.ClientID && a.ClientSecretKey == b.ClientSecretKey
}

// signInSecret reads Secret headscale-oidc; a missing one reads as empty.
func (r *TenantReconciler) signInSecret(ctx context.Context, namespace string) (*corev1.Secret, error) {
	secret := &corev1.Secret{}

	err := r.APIReader.Get(ctx, client.ObjectKey{Namespace: namespace, Name: workload.SignInSecretName}, secret)
	if err != nil && !apierrors.IsNotFound(err) {
		return nil, err
	}

	return secret, nil
}

// signInSecretValue returns the secret under key, or nil if headscale would
// not accept it: it trims the file and refuses to start on an empty one.
func signInSecretValue(secret *corev1.Secret, key string) []byte {
	value := bytes.TrimSpace(secret.Data[key])
	if len(value) == 0 {
		return nil
	}

	return value
}

// ensureSignInSecret stores value as the secret the pod mounts and returns
// the version to roll the pod on, which changes only with the value. A nil
// value leaves the stored one.
func (r *TenantReconciler) ensureSignInSecret(ctx context.Context, namespace, tenant string, value []byte) (string, error) {
	desired := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: workload.SignInActiveSecretName, Namespace: namespace, Labels: workload.CommonLabels(tenant)},
		Type:       corev1.SecretTypeOpaque,
		Data:       map[string][]byte{hsconfig.SignInSecretFile: value},
	}
	existing := &corev1.Secret{}

	if value == nil {
		if err := r.APIReader.Get(ctx, client.ObjectKeyFromObject(desired), existing); err != nil {
			return "", err
		}

		return existing.ResourceVersion, nil
	}

	err := r.upsert(ctx, desired, existing,
		func() bool { return equality.Semantic.DeepEqual(existing.Data, desired.Data) },
		func() { existing.Data = desired.Data })
	if err != nil {
		return "", err
	}

	// upsert leaves existing empty when it created desired.
	return cmp.Or(existing.ResourceVersion, desired.ResourceVersion), nil
}

// clearSignInSecret empties the stored copy once no pod uses it. The
// operator holds no right to delete Secrets.
func (r *TenantReconciler) clearSignInSecret(ctx context.Context, namespace string) error {
	existing := &corev1.Secret{}

	err := r.APIReader.Get(ctx, client.ObjectKey{Namespace: namespace, Name: workload.SignInActiveSecretName}, existing)
	if apierrors.IsNotFound(err) || (err == nil && len(existing.Data) == 0) {
		return nil
	}

	if err != nil {
		return err
	}

	existing.Data = nil

	return r.Update(ctx, existing)
}

func (r *TenantReconciler) signInChecker() SignInChecker {
	if r.SignIn != nil {
		return r.SignIn
	}

	return signin.NewChecker()
}

// signInConfig is the config section of the active setting.
func signInConfig(active *tenancyv1alpha1.SignInStatus) *hsconfig.SignIn {
	if active == nil {
		return nil
	}

	return &hsconfig.SignIn{
		Issuer:         active.Issuer,
		ClientID:       active.ClientID,
		AllowedEmails:  active.AllowedEmails,
		AllowedDomains: active.AllowedDomains,
	}
}

// signInMount stores the secret of the active setting and returns its mount.
func (r *TenantReconciler) signInMount(ctx context.Context, namespace string, tenant *tenancyv1alpha1.Tenant, secret []byte) (*workload.SignInSecret, error) {
	active := tenant.Status.SignIn
	if active == nil {
		return nil, nil //nolint:nilnil // nil is "sign-in is off".
	}

	version, err := r.ensureSignInSecret(ctx, namespace, tenant.Name, secret)
	if err != nil {
		return nil, err
	}

	mount := &workload.SignInSecret{Version: version}
	if active.RestartedAt != nil {
		mount.RestartedAt = active.RestartedAt.UTC().Format(time.RFC3339)
	}

	return mount, nil
}

// reportSignIn writes SignInReady once per reconcile, after the workload
// has converged, and restarts an instance that started without its service.
func (r *TenantReconciler) reportSignIn(ctx context.Context, tenant *tenancyv1alpha1.Tenant, out signInOutcome, instance stageResult) {
	if tenant.Status.SignIn == nil && instance.ok {
		if err := r.clearSignInSecret(ctx, r.identifiers(tenant.Name).Namespace); err != nil {
			logf.FromContext(ctx).Error(err, "clear the unused sign-in secret; retried")
		}
	}
	if tenant.Spec.SignIn == nil {
		meta.RemoveStatusCondition(&tenant.Status.Conditions, tenancyv1alpha1.ConditionSignInReady)

		return
	}

	switch {
	case !out.ready:
	case instance.suspended:
		out = signInOutcome{reason: tenancyv1alpha1.ReasonSuspended, message: "nobody can join while the tenant is suspended"}
	case !instance.ok:
		out = signInOutcome{reason: tenancyv1alpha1.ReasonSignInStarting, message: "waiting for the instance to start with the new settings"}
	default:
		out = r.confirmSignIn(ctx, tenant, out)
	}

	status := metav1.ConditionFalse
	if out.ready {
		status = metav1.ConditionTrue
	}

	r.setCondition(tenant, tenancyv1alpha1.ConditionSignInReady, status, out.reason, out.message)
}

// confirmSignIn checks that the running instance has loaded the service,
// and asks for a restart if it has not. Its caller has just seen the
// service answer, so a restart can help.
func (r *TenantReconciler) confirmSignIn(ctx context.Context, tenant *tenancyv1alpha1.Tenant, out signInOutcome) signInOutcome {
	loaded, err := r.signInLoaded(ctx, r.identifiers(tenant.Name).Namespace)
	if err != nil {
		logf.FromContext(ctx).Info("ask the instance whether sign-in is on", "error", err.Error())

		return signInOutcome{reason: tenancyv1alpha1.ReasonInstanceUnreachable, message: "the instance did not say whether sign-in is on"}
	}

	active := tenant.Status.SignIn.DeepCopy()

	if loaded {
		active.Restarts = 0
		tenant.Status.SignIn = active

		return out
	}

	now := r.now()
	if active.RestartedAt != nil && now.Before(active.RestartedAt.Add(signInRestartDelay(active.Restarts))) {
		return signInOutcome{
			reason:  tenancyv1alpha1.ReasonSignInStarting,
			message: "the instance started without reaching the sign-in service; it is restarted again later",
		}
	}

	active.RestartedAt = &metav1.Time{Time: now.Truncate(time.Second)}
	active.Restarts++
	tenant.Status.SignIn = active

	logf.FromContext(ctx).Info("restarting instance to load its sign-in service", "issuer", active.Issuer, "restarts", active.Restarts)

	return signInOutcome{
		reason:  tenancyv1alpha1.ReasonSignInStarting,
		message: "the instance started without reaching the sign-in service; restarting it",
	}
}

// signInRestartDelay is the wait after the given number of restarts.
func signInRestartDelay(restarts int32) time.Duration {
	delay := signInRestartInterval
	for i := int32(1); i < restarts && delay < signInRestartMaxInterval; i++ {
		delay *= 2
	}

	return min(delay, signInRestartMaxInterval)
}

// signInLoaded asks the instance for its callback address, which exists
// only when headscale loaded the service. Without a sign-in in progress it
// answers 400.
func (r *TenantReconciler) signInLoaded(ctx context.Context, namespace string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, signInProbeTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.instanceURL(namespace)+signInCallbackPath, nil)
	if err != nil {
		return false, err
	}

	httpClient := r.HTTPClient
	if httpClient == nil {
		httpClient = headscaleapi.NewHTTPClient()
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return false, err
	}
	defer func() { _ = resp.Body.Close() }()

	switch {
	case resp.StatusCode == http.StatusNotFound:
		return false, nil
	case resp.StatusCode >= http.StatusInternalServerError:
		return false, fmt.Errorf("answered %d", resp.StatusCode)
	default:
		return true, nil
	}
}

// signInRequeue is how soon to look at a converged tenant again; 0 without
// sign-in, whose tenants are reconciled on events alone.
func signInRequeue(tenant *tenancyv1alpha1.Tenant) time.Duration {
	switch {
	case tenant.Spec.SignIn == nil || isSuspended(tenant):
		return 0
	case meta.IsStatusConditionTrue(tenant.Status.Conditions, tenancyv1alpha1.ConditionSignInReady):
		return signInRecheck
	default:
		return signInRetry
	}
}
