package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"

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
)

// errAPIKeyOutput means `headscale apikeys create` printed something that is
// not an API key. It never carries the output.
var errAPIKeyOutput = errors.New("output of `headscale apikeys create` is not an API key")

// apiKeyPattern accepts headscale's key formats: hskey-api-<identifier>-
// <secret> (0.28+) and the legacy <prefix>.<secret>.
var apiKeyPattern = regexp.MustCompile(`^(hskey-api-[A-Za-z0-9]{6,32}-[A-Za-z0-9_-]{16,128}|[A-Za-z0-9_-]{7}\.[A-Za-z0-9_-]{16,128})$`)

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
//   - Secret absent or empty, or the instance answers 401: a new key is
//     minted by exec'ing `headscale apikeys create` in the tenant's ready
//     pod, written to the Secret, then verified.
//   - Any other API failure is transient; the stored key is kept.
//
// The key is never logged, put in status, an event or an error.
func (r *TenantReconciler) ensureAdminKey(ctx context.Context, tenant *tenancyv1alpha1.Tenant) stageResult {
	namespace := r.identifiers(tenant.Name).Namespace

	existing, stored, res := r.readSecretValue(ctx, namespace, AdminKeySecretName, AdminKeySecretKey)
	if !res.ok {
		return res
	}

	if stored != "" {
		err := r.verifyAdminKey(ctx, namespace, stored)
		switch {
		case err == nil:
			tenant.Status.AdminKeySecret = AdminKeySecretName

			return succeeded(fmt.Sprintf("admin API key in Secret %s/%s verified", namespace, AdminKeySecretName))
		case !errors.Is(err, headscaleapi.ErrUnauthorized):
			return instanceUnreachable(err)
		}

		logf.FromContext(ctx).Info("stored admin API key was rejected (401); minting a replacement",
			"namespace", namespace, "secret", AdminKeySecretName)
	}

	key, res := r.mintAdminKey(ctx, tenant.Name, namespace)
	if !res.ok {
		return res
	}

	desired := keySecret(namespace, tenant.Name, AdminKeySecretName, map[string][]byte{AdminKeySecretKey: []byte(key)}, nil)
	if res := r.writeKeySecret(ctx, existing, desired); !res.ok {
		return res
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

	return succeeded(fmt.Sprintf("admin API key minted into Secret %s/%s and verified", namespace, AdminKeySecretName))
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

	out, err := r.Executor.Exec(ctx, podexec.Request{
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
// metadata only.
func keySecret(namespace, tenant, name string, data map[string][]byte, annotations map[string]string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Namespace:   namespace,
			Labels:      tenantLabels(tenant),
			Annotations: annotations,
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
