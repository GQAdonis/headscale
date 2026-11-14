package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/headscaleapi"
	"github.com/juanfont/headscale/controlplane/internal/podexec"
	"github.com/juanfont/headscale/controlplane/internal/workload"
)

// AdminKeySecretName is the Secret in tenant-<name> holding the instance's
// admin API key under AdminKeySecretKey. Changes 5 (/verify fan-out) and 6
// (e2e harness) read the key from here.
//
//nolint:gosec // G101: a Secret name and key, not credentials.
const (
	AdminKeySecretName = "headscale-admin"
	AdminKeySecretKey  = "api-key"

	// AnnotationAdminKeyID is the identifier (display prefix, not secret)
	// of the stored admin key.
	AnnotationAdminKeyID = "tenancy.know-me.tools/admin-key-id"
	// AnnotationAdminKeyPendingExpire lists, comma-separated, identifiers
	// of replaced admin keys not yet expired on the instance. Expiry is
	// retried on every reconcile until it succeeds (security review 6.4,
	// M3).
	AnnotationAdminKeyPendingExpire = "tenancy.know-me.tools/admin-key-pending-expire"
	// AnnotationAdminKeyOrphaned lists, comma-separated, on the tenant
	// namespace, identifiers of admin keys minted by a reconcile whose
	// Secret write failed and whose immediate expiry also failed. The next
	// reconcile expires them first (W-06). Identifiers are display
	// prefixes, never key material.
	AnnotationAdminKeyOrphaned = "tenancy.know-me.tools/admin-key-orphaned"
)

// orphanCleanupTimeout bounds the expiry of a minted key whose Secret write
// failed, and the namespace write recording it. It runs on a context
// detached from the reconcile's, which may be the reason the write failed.
const orphanCleanupTimeout = 10 * time.Second

// DefaultExecTimeout bounds `headscale apikeys create` (security review
// 6.4, N1): a hung exec stream cannot pin a reconcile worker.
const DefaultExecTimeout = 30 * time.Second

// errAPIKeyOutput means `headscale apikeys create` printed something that is
// not an API key. It never carries the output.
var errAPIKeyOutput = errors.New("output of `headscale apikeys create` is not an API key")

// apiKeyPattern accepts headscale's key formats: hskey-api-<identifier>-
// <secret> (0.28+) and the legacy <prefix>.<secret>.
var apiKeyPattern = regexp.MustCompile(`^(hskey-api-[A-Za-z0-9]{6,32}-[A-Za-z0-9_-]{16,128}|[A-Za-z0-9_-]{7}\.[A-Za-z0-9_-]{16,128})$`)

// apiKeyIDPattern captures the identifier of a current-format key.
var apiKeyIDPattern = regexp.MustCompile(`^hskey-api-([A-Za-z0-9]{6,32})-`)

// legacyAPIKeyPrefixLen is the prefix length of legacy <prefix>.<secret>
// keys.
const legacyAPIKeyPrefixLen = 7

// apiKeyID returns the identifier headscale looks a key up by: the
// <identifier> of hskey-api-<identifier>-<secret>, or the 7-character
// prefix of a legacy key; "" for anything else. It is not secret.
func apiKeyID(key string) string {
	if m := apiKeyIDPattern.FindStringSubmatch(key); m != nil {
		return m[1]
	}

	if prefix, _, found := strings.Cut(key, "."); found && len(prefix) == legacyAPIKeyPrefixLen {
		return prefix
	}

	return ""
}

// apiKeyCommand is run in the tenant pod. --output json makes the CLI print
// the key as one JSON string; the CLI reaches the server through its unix
// socket, which needs no credential (local trust).
func (r *TenantReconciler) apiKeyCommand() []string {
	expiration := r.Instance.APIKeyExpiration
	if expiration == "" {
		expiration = DefaultAPIKeyExpiration
	}

	return []string{workload.HeadscaleBinary, "apikeys", "create", "--expiration", expiration, "--output", "json"}
}

// parseAPIKey extracts the key from the CLI's stdout. It looks at the last
// non-empty line (anything the CLI logs goes before it) and accepts a JSON
// string or a bare key. Errors report sizes, never content.
func parseAPIKey(stdout []byte) (string, error) {
	lines := bytes.Split(bytes.TrimSpace(stdout), []byte("\n"))
	last := bytes.TrimSpace(lines[len(lines)-1])

	key := string(last)

	if bytes.HasPrefix(last, []byte(`"`)) {
		if err := json.Unmarshal(last, &key); err != nil {
			return "", fmt.Errorf("%w (%d bytes, last line is not a JSON string)", errAPIKeyOutput, len(stdout))
		}
	}

	if !apiKeyPattern.MatchString(key) {
		return "", fmt.Errorf("%w (%d bytes)", errAPIKeyOutput, len(stdout))
	}

	return key, nil
}

// ensureAdminKey makes sure Secret headscale-admin holds a key the instance
// accepts (decision 1a):
//
//   - Secret present and GET /api/v1/health answers 200: nothing changes.
//   - The instance answers 401: a new key is minted only if the
//     unauthenticated /health answers 200. headscale answers 401 to every
//     authenticated call while its database is down, so without this check
//     a database outage would mint a fresh 90-day key on every reconcile
//     (security review 6.4, M3).
//   - Secret absent or empty: a new key is minted by exec'ing
//     `headscale apikeys create` in the tenant's ready pod, written to the
//     Secret, then verified.
//   - Any other API failure is transient; the stored key is kept.
//
// A replaced key is expired on the instance once the new one verifies. Its
// identifier stays in annotation admin-key-pending-expire until expiry
// succeeds; until then AdminKeyReady is False (AdminKeyExpirePending) and
// expiry is retried. Identifiers recorded on the namespace by a reconcile
// whose Secret write failed after a mint (adminkey_orphan.go) join the
// pending expiries.
//
// The key is never logged, put in status, an event or an error.
func (r *TenantReconciler) ensureAdminKey(ctx context.Context, tenant *tenancyv1alpha1.Tenant) stageResult {
	namespace := r.identifiers(tenant.Name).Namespace

	existing, stored, res := r.readSecretValue(ctx, namespace, AdminKeySecretName, AdminKeySecretKey)
	if !res.ok {
		return res
	}

	orphaned, res := r.orphanedKeyIDs(ctx, namespace)
	if !res.ok {
		return res
	}

	pending := unionIDs(pendingKeyIDs(existing), orphaned)

	if stored != "" {
		err := r.verifyAdminKey(ctx, namespace, stored)
		switch {
		case err == nil:
			tenant.Status.AdminKeySecret = AdminKeySecretName

			return r.expireReplacedKeys(ctx, namespace, stored, pending, orphaned)
		case !errors.Is(err, headscaleapi.ErrUnauthorized):
			return instanceUnreachable(err)
		}

		if err := r.instanceReady(ctx, namespace); err != nil {
			return stageResult{
				reason: tenancyv1alpha1.ReasonInstanceUnreachable,
				message: "the instance rejected the stored admin API key (401) while its /health reports it is not ready; " +
					"no replacement is minted until it is: " + err.Error(),
				err: fmt.Errorf("instance not ready after 401: %w", err),
			}
		}

		logf.FromContext(ctx).Info("stored admin API key was rejected (401); minting a replacement",
			"namespace", namespace, "secret", AdminKeySecretName)

		if old := apiKeyID(stored); old != "" && !slices.Contains(pending, old) {
			pending = append(pending, old)
		}
	}

	key, res := r.mintAdminKey(ctx, tenant.Name, namespace)
	if !res.ok {
		return res
	}

	annotations := map[string]string{AnnotationAdminKeyID: apiKeyID(key)}
	if len(pending) > 0 {
		annotations[AnnotationAdminKeyPendingExpire] = strings.Join(pending, ",")
	}

	desired := keySecret(namespace, tenant, AdminKeySecretName, map[string][]byte{AdminKeySecretKey: []byte(key)}, annotations)
	if res := r.writeKeySecret(ctx, existing, desired); !res.ok {
		// The key is valid on the instance but stored nowhere: it must not
		// stay valid and untracked (W-06).
		return r.discardMintedKey(ctx, namespace, key, res)
	}

	tenant.Status.AdminKeySecret = AdminKeySecretName

	if err := r.verifyAdminKey(ctx, namespace, key); err != nil {
		if errors.Is(err, headscaleapi.ErrUnauthorized) {
			return stageResult{
				reason:  tenancyv1alpha1.ReasonAdminKeyBootstrapFailed,
				message: "a freshly minted admin API key was rejected (401) by the instance",
				err:     fmt.Errorf("verify minted admin key: %w", err),
			}
		}

		return instanceUnreachable(err)
	}

	// The mint is logged by mintAdminKey; the condition describes the
	// resulting state so the next reconcile does not rewrite it.
	return r.expireReplacedKeys(ctx, namespace, key, pending, orphaned)
}

// adminKeyVerifiedMessage is the AdminKeyReady message for a verified key.
func adminKeyVerifiedMessage(namespace string) string {
	return fmt.Sprintf("admin API key in Secret %s/%s verified", namespace, AdminKeySecretName)
}

// pendingKeyIDs reads annotation admin-key-pending-expire.
func pendingKeyIDs(secret *corev1.Secret) []string {
	if secret == nil {
		return nil
	}

	return splitIDs(secret.Annotations[AnnotationAdminKeyPendingExpire])
}

// unionIDs returns a followed by the identifiers of b not already in a.
func unionIDs(a, b []string) []string {
	out := slices.Clone(a)

	for _, id := range b {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}

	return out
}

// splitIDs parses a comma-separated identifier list, dropping blanks and
// duplicates.
func splitIDs(value string) []string {
	ids := []string{}

	for id := range strings.SplitSeq(value, ",") {
		if id = strings.TrimSpace(id); id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}

	return ids
}

// expireReplacedKeys expires every pending key identifier except the
// current key's, with the current key, then records what is still pending
// on the Secret and drops the namespace's orphaned identifiers, which are
// now either expired or tracked there. A key the instance no longer knows
// counts as expired.
//
// The success message is the same whether or not keys were just expired,
// so a successful replacement is not followed by a status rewrite on the
// next reconcile (W-07); the expiry itself is logged.
func (r *TenantReconciler) expireReplacedKeys(ctx context.Context, namespace, currentKey string, pending, orphaned []string) stageResult {
	okMessage := adminKeyVerifiedMessage(namespace)

	if len(pending) == 0 {
		return succeeded(okMessage)
	}

	api, err := r.apiClient(namespace, currentKey)
	if err != nil {
		return instanceUnreachable(err)
	}

	current := apiKeyID(currentKey)

	var (
		remaining []string
		errs      []error
	)

	for _, id := range pending {
		if id == current {
			continue
		}

		err := api.ExpireAPIKey(ctx, id)
		switch {
		case err == nil:
			logf.FromContext(ctx).Info("expired replaced admin API key", "namespace", namespace, "keyID", id)
		case errors.Is(err, headscaleapi.ErrNotFound):
			logf.FromContext(ctx).Info("replaced admin API key is already gone", "namespace", namespace, "keyID", id)
		default:
			remaining = append(remaining, id)
			errs = append(errs, err)
		}
	}

	if res := r.recordPendingKeyIDs(ctx, namespace, remaining); !res.ok {
		return res
	}

	if res := r.forgetOrphanedKeyIDs(ctx, namespace, orphaned); !res.ok {
		return res
	}

	if len(remaining) > 0 {
		err := errors.Join(errs...)

		return stageResult{
			reason: tenancyv1alpha1.ReasonAdminKeyExpirePending,
			message: fmt.Sprintf("could not expire %d replaced admin API key(s) (%s); retrying: %v",
				len(remaining), strings.Join(remaining, ","), err),
			err: fmt.Errorf("expire replaced admin keys: %w", err),
		}
	}

	logf.FromContext(ctx).Info("replaced admin API keys expired", "namespace", namespace, "count", len(pending))

	return succeeded(okMessage)
}

// recordPendingKeyIDs rewrites (or removes) annotation
// admin-key-pending-expire on Secret headscale-admin.
func (r *TenantReconciler) recordPendingKeyIDs(ctx context.Context, namespace string, ids []string) stageResult {
	secret, _, res := r.readSecretValue(ctx, namespace, AdminKeySecretName, AdminKeySecretKey)
	if !res.ok || secret == nil {
		return res
	}

	want := strings.Join(ids, ",")
	if secret.Annotations[AnnotationAdminKeyPendingExpire] == want {
		return succeeded("")
	}

	updated := secret.DeepCopy()
	updated.Annotations = maps.Clone(secret.Annotations)

	if updated.Annotations == nil {
		updated.Annotations = map[string]string{}
	}

	if want == "" {
		delete(updated.Annotations, AnnotationAdminKeyPendingExpire)
	} else {
		updated.Annotations[AnnotationAdminKeyPendingExpire] = want
	}

	if err := r.Update(ctx, updated); err != nil {
		return apiError(fmt.Sprintf("record pending key expiry on Secret %s/%s", namespace, AdminKeySecretName), err)
	}

	return succeeded("")
}

// instanceReady calls the instance's unauthenticated /health.
func (r *TenantReconciler) instanceReady(ctx context.Context, namespace string) error {
	api, err := r.apiClient(namespace, "")
	if err != nil {
		return err
	}

	return api.Ready(ctx)
}

func (r *TenantReconciler) verifyAdminKey(ctx context.Context, namespace, key string) error {
	api, err := r.apiClient(namespace, key)
	if err != nil {
		return err
	}

	return api.Health(ctx)
}

func instanceUnreachable(err error) stageResult {
	return stageResult{
		reason:  tenancyv1alpha1.ReasonInstanceUnreachable,
		message: err.Error(),
		err:     err,
	}
}

// mintAdminKey execs `headscale apikeys create` in the tenant's ready pod.
func (r *TenantReconciler) mintAdminKey(ctx context.Context, tenant, namespace string) (string, stageResult) {
	if r.Executor == nil {
		return "", configInvalid(errors.New("the operator has no pod executor configured"))
	}

	pod, res := r.readyPod(ctx, tenant, namespace)
	if !res.ok {
		return "", res
	}

	timeout := r.ExecTimeout
	if timeout <= 0 {
		timeout = DefaultExecTimeout
	}

	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	out, err := r.Executor.Exec(execCtx, podexec.Request{
		Namespace: namespace,
		Pod:       pod,
		Container: workload.ContainerName,
		Command:   r.apiKeyCommand(),
	})
	if err != nil {
		return "", stageResult{
			reason:  tenancyv1alpha1.ReasonAdminKeyBootstrapFailed,
			message: fmt.Sprintf("exec `headscale apikeys create` in %s/%s: %v", namespace, pod, err),
			err:     fmt.Errorf("exec apikeys create: %w", err),
		}
	}

	key, err := parseAPIKey(out.Stdout)
	if err != nil {
		// A different CLI output format means a different image; retrying
		// soon cannot help.
		return "", stageResult{
			reason:       tenancyv1alpha1.ReasonAdminKeyBootstrapFailed,
			message:      fmt.Sprintf("exec in %s/%s: %v", namespace, pod, err),
			requeueAfter: permanentFailureRequeue,
		}
	}

	logf.FromContext(ctx).Info("minted admin API key by exec", "namespace", namespace, "pod", pod)

	return key, succeeded("")
}

// readyPod returns the name of the tenant's Ready, running headscale pod,
// selected by the tenant's labels in its own namespace only.
func (r *TenantReconciler) readyPod(ctx context.Context, tenant, namespace string) (string, stageResult) {
	pods := &corev1.PodList{}

	err := r.APIReader.List(ctx, pods, client.InNamespace(namespace),
		client.MatchingLabelsSelector{Selector: labels.SelectorFromSet(workload.SelectorLabels(tenant))})
	if err != nil {
		return "", apiError("list headscale pods in "+namespace, err)
	}

	for i := range pods.Items {
		if podReady(&pods.Items[i]) {
			return pods.Items[i].Name, succeeded("")
		}
	}

	return "", stageResult{
		reason:       tenancyv1alpha1.ReasonInstanceProgressing,
		message:      fmt.Sprintf("no Ready headscale pod in %s yet", namespace),
		requeueAfter: instanceProgressRequeue,
	}
}

func podReady(p *corev1.Pod) bool {
	if !p.DeletionTimestamp.IsZero() || p.Status.Phase != corev1.PodRunning {
		return false
	}

	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue
		}
	}

	return false
}

// readSecretValue returns the Secret (nil if absent) and the value under
// key ("" if absent).
func (r *TenantReconciler) readSecretValue(ctx context.Context, namespace, name, key string) (*corev1.Secret, string, stageResult) {
	secret := &corev1.Secret{}

	err := r.APIReader.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, secret)
	switch {
	case apierrors.IsNotFound(err):
		return nil, "", succeeded("")
	case err != nil:
		return nil, "", apiError(fmt.Sprintf("get Secret %s/%s", namespace, name), err)
	}

	return secret, string(secret.Data[key]), succeeded("")
}

// keySecret renders a Secret holding a key. annotations carry non-secret
// metadata only; the Tenant UID annotation is always added (N7).
func keySecret(namespace string, tenant *tenancyv1alpha1.Tenant, name string, data map[string][]byte, annotations map[string]string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Namespace:   namespace,
			Labels:      tenantLabels(tenant.Name),
			Annotations: merged(annotations, tenantUIDAnnotation(tenant)),
		},
		Type: corev1.SecretTypeOpaque,
		Data: data,
	}
}

// writeKeySecret creates desired or replaces the existing Secret's data,
// merging labels and annotations. Values are never logged.
func (r *TenantReconciler) writeKeySecret(ctx context.Context, existing, desired *corev1.Secret) stageResult {
	ref := desired.Namespace + "/" + desired.Name

	if existing == nil {
		if err := r.Create(ctx, desired); err != nil {
			return apiError("create Secret "+ref, err)
		}

		logf.FromContext(ctx).Info("created tenant key Secret", "namespace", desired.Namespace, "secret", desired.Name)

		return succeeded("")
	}

	if equality.Semantic.DeepEqual(existing.Data, desired.Data) &&
		containsAll(existing.Labels, desired.Labels) && containsAll(existing.Annotations, desired.Annotations) {
		return succeeded("")
	}

	updated := existing.DeepCopy()
	updated.Data = maps.Clone(desired.Data)
	updated.StringData = nil
	updated.Labels = merged(existing.Labels, desired.Labels)
	updated.Annotations = merged(existing.Annotations, desired.Annotations)

	if err := r.Update(ctx, updated); err != nil {
		return apiError("update Secret "+ref, err)
	}

	logf.FromContext(ctx).Info("replaced tenant key Secret", "namespace", desired.Namespace, "secret", desired.Name)

	return succeeded("")
}
