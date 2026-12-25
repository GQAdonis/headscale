package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/headscaleapi"
	"github.com/juanfont/headscale/controlplane/internal/hsconfig"
	"github.com/juanfont/headscale/controlplane/internal/naming"
	"github.com/juanfont/headscale/controlplane/internal/podexec"
	"github.com/juanfont/headscale/controlplane/internal/workload"
)

// Default instance settings; cmd/operator exposes each as a flag.
//
// There is deliberately no default headscale image (operator decision
// 2026-11-11): gen/client/v1 targets the HTTP /api/v1 that is unreleased
// (CHANGELOG 0.30.0), and every published image up to 0.29.x serves the
// older gRPC-gateway REST API instead. --headscale-image is required and
// must be pinned by digest; the e2e harness builds the image from this tree.
const (
	// DefaultAPIKeyExpiration is passed to `headscale apikeys create
	// --expiration` (headscale's own default).
	DefaultAPIKeyExpiration = "90d"
	// DefaultPreAuthKeyExpiration is the lifetime of the tenant's pre-auth
	// key.
	DefaultPreAuthKeyExpiration = 24 * time.Hour

	// instanceProgressRequeue polls a Deployment that is rolling out, in
	// addition to the Deployment watch.
	instanceProgressRequeue = 10 * time.Second
)

// PodExecutor runs a command in a pod. podexec.Executor implements it;
// tests substitute a fake.
type PodExecutor interface {
	Exec(ctx context.Context, req podexec.Request) (podexec.Result, error)
}

// InstanceConfig holds the operator-wide settings of tenant instances.
type InstanceConfig struct {
	// BaseDomain is --base-domain; empty means naming.BaseDomain.
	BaseDomain string
	// Image is the default headscale image, pinned by digest. A Tenant's
	// spec.headscaleImage overrides it (image.go).
	Image string
	// AllowedImageRepositories are the repositories (or prefixes ending in
	// "/") a spec.headscaleImage override may come from; empty means the
	// repository of Image. Image itself is always allowed.
	AllowedImageRepositories []string
	// Network names the peers in the tenant allow NetworkPolicies.
	Network workload.NetworkConfig
	// DERP is the shared DERP region (seam for shared-derp-verify-fanout);
	// a zero RegionID means hsconfig.DefaultDERPRegion(BaseDomain).
	DERP hsconfig.DERPRegion
	// Nameservers are dns.nameservers.global; empty means the renderer's
	// defaults.
	Nameservers []string
	// LogLevel is headscale's log.level; empty means info.
	LogLevel string
	// StorageSize and StorageClassName shape the PVC.
	StorageSize      resource.Quantity
	StorageClassName string
	// APIKeyExpiration is the `--expiration` of minted admin keys, in
	// headscale's duration syntax (e.g. 90d).
	APIKeyExpiration string
	// PreAuthKeyExpiration is the lifetime of minted pre-auth keys.
	PreAuthKeyExpiration time.Duration
	// DefaultSignInIssuer is the sign-in service of a Tenant whose
	// spec.signIn names none; empty means such a Tenant must name one.
	DefaultSignInIssuer string
}

func (r *TenantReconciler) baseDomain() string {
	if r.Instance.BaseDomain == "" {
		return naming.BaseDomain
	}

	return r.Instance.BaseDomain
}

func (r *TenantReconciler) identifiers(tenant string) naming.Identifiers {
	return naming.DeriveFor(tenant, r.baseDomain())
}

func (r *TenantReconciler) derpRegion() hsconfig.DERPRegion {
	if r.Instance.DERP.RegionID == 0 {
		return hsconfig.DefaultDERPRegion(r.baseDomain())
	}

	return r.Instance.DERP
}

func (r *TenantReconciler) now() time.Time {
	if r.Clock != nil {
		return r.Clock()
	}

	return time.Now()
}

// instanceURL is the in-cluster address of a tenant's /api/v1.
func (r *TenantReconciler) instanceURL(namespace string) string {
	if r.InstanceURL != nil {
		return r.InstanceURL(namespace)
	}

	return fmt.Sprintf("http://%s.%s.svc:%d", workload.ServiceName, namespace, hsconfig.HTTPPort)
}

// apiClient returns a client for a tenant instance. headscaleapi.New caps
// response bodies and refuses redirects whatever HTTP client is used
// (security review 6.4, N1).
func (r *TenantReconciler) apiClient(namespace, apiKey string) (*headscaleapi.Client, error) {
	return headscaleapi.New(r.instanceURL(namespace), apiKey, r.HTTPClient)
}

func configInvalid(err error) stageResult {
	return stageResult{
		reason:       tenancyv1alpha1.ReasonConfigInvalid,
		message:      err.Error(),
		requeueAfter: permanentFailureRequeue,
	}
}

// renderTenantConfig renders the tenant's headscale config from its
// identifiers and the prefixes recorded in status by AddressesAllocated.
func (r *TenantReconciler) renderTenantConfig(tenant string, ids naming.Identifiers, status *tenancyv1alpha1.TenantStatus, accessRules bool) (hsconfig.Rendered, error) {
	v4, err := netip.ParsePrefix(status.IPv4Prefix)
	if err != nil {
		return hsconfig.Rendered{}, fmt.Errorf("status.ipv4Prefix %q: %w", status.IPv4Prefix, err)
	}

	v6, err := netip.ParsePrefix(status.IPv6Prefix)
	if err != nil {
		return hsconfig.Rendered{}, fmt.Errorf("status.ipv6Prefix %q: %w", status.IPv6Prefix, err)
	}

	rendered, err := hsconfig.Render(hsconfig.Params{
		Tenant:             tenant,
		ServerURL:          "https://" + ids.Hostname,
		MagicDNSBaseDomain: ids.MagicDNSBaseDomain,
		IPv4Prefix:         v4,
		IPv6Prefix:         v6,
		Nameservers:        r.Instance.Nameservers,
		LogLevel:           r.Instance.LogLevel,
		DERP:               r.derpRegion(),
		DBConnectionLimit:  r.dbConnectionLimit(),
		SignIn:             signInConfig(status.SignIn),
		AccessRules:        accessRules,
	})
	if err != nil {
		return hsconfig.Rendered{}, fmt.Errorf("render headscale config: %w", err)
	}

	return rendered, nil
}

// ensureInstance renders the tenant config and converges the workload:
// ConfigMap, PVC, allow NetworkPolicies, Deployment and Service. It
// succeeds once the Deployment is available. For a suspended tenant the
// Deployment is converged to 0 replicas and the stage reports
// InstanceReady=False/Suspended, which runStages does not count as a
// failure (suspend.go). The image is spec.headscaleImage or the operator
// default; status.headscaleImage follows it only once rolled out (image.go).
// Sign-in is settled first and reported on its own condition; it never
// changes this stage's result (signin.go).
func (r *TenantReconciler) ensureInstance(ctx context.Context, tenant *tenancyv1alpha1.Tenant) stageResult {
	signIn := r.resolveSignIn(ctx, tenant)
	res := r.convergeInstance(ctx, tenant, signIn.secret)
	r.reportSignIn(ctx, tenant, signIn, res)

	return res
}

// convergeInstance does the work of ensureInstance for the sign-in setting in
// status.signIn; signInSecret is its client secret, or nil to keep the stored
// copy.
func (r *TenantReconciler) convergeInstance(ctx context.Context, tenant *tenancyv1alpha1.Tenant, signInSecret []byte) stageResult {
	image, err := r.desiredImage(tenant)
	if err != nil {
		return configInvalid(err)
	}

	if err := r.Instance.Network.Validate(); err != nil {
		return configInvalid(err)
	}

	ids := r.identifiers(tenant.Name)

	rendered, err := r.renderTenantConfig(tenant.Name, ids, &tenant.Status, tenant.Spec.Access != nil)
	if err != nil {
		return configInvalid(err)
	}

	signInMount, err := r.signInMount(ctx, ids.Namespace, tenant, signInSecret)
	if err != nil {
		return apiError("apply Secret "+workload.SignInActiveSecretName+" in "+ids.Namespace, err)
	}

	params := workload.Params{
		Tenant:             tenant.Name,
		Namespace:          ids.Namespace,
		Image:              image,
		Rendered:           rendered,
		StorageSize:        r.Instance.StorageSize,
		StorageClassName:   r.Instance.StorageClassName,
		DatabaseSecretName: DatabaseSecretName,
		Suspended:          isSuspended(tenant),
		SignInSecret:       signInMount,
	}

	steps := []struct {
		what string
		run  func() error
	}{
		{"ConfigMap " + workload.ConfigMapName, func() error { return r.ensureConfigMap(ctx, workload.ConfigMap(params)) }},
		{"PersistentVolumeClaim " + workload.PVCName, func() error { return r.ensurePVC(ctx, workload.PersistentVolumeClaim(params)) }},
		{"allow NetworkPolicies", func() error { return r.ensureAllowPolicies(ctx, ids.Namespace, tenant) }},
		{"Service " + workload.ServiceName, func() error { return r.ensureService(ctx, workload.Service(params)) }},
	}

	for _, s := range steps {
		if err := s.run(); err != nil {
			return apiError("apply "+s.what+" in "+ids.Namespace, err)
		}
	}

	deploy, previousImage, err := r.ensureDeployment(ctx, workload.Deployment(params))
	if err != nil {
		return apiError("apply Deployment "+workload.DeploymentName+" in "+ids.Namespace, err)
	}

	if previousImage != "" && previousImage != image {
		r.recordImageChange(ctx, tenant, previousImage, image)
	}

	if params.Suspended {
		// 0 replicas: no rollout completes, so status.headscaleImage keeps
		// the image that last ran until the tenant resumes.
		return suspendedInstance(ids.Namespace, deploy)
	}

	switch running := tenant.Status.HeadscaleImage; {
	case rolloutComplete(deploy, image):
		tenant.Status.HeadscaleImage = image
	case running != "" && running != image:
		return upgradingInstance(ids.Namespace, running, image)
	}

	if !deploymentAvailable(deploy) {
		return stageResult{
			reason:       tenancyv1alpha1.ReasonInstanceProgressing,
			message:      fmt.Sprintf("Deployment %s/%s is not available yet", ids.Namespace, workload.DeploymentName),
			requeueAfter: instanceProgressRequeue,
		}
	}

	return succeeded(fmt.Sprintf("headscale %s available at %s (server_url https://%s)",
		ids.Namespace, r.instanceURL(ids.Namespace), ids.Hostname))
}

// deploymentAvailable reports whether the current spec is rolled out with
// at least one available replica.
func deploymentAvailable(d *appsv1.Deployment) bool {
	if d.Status.ObservedGeneration < d.Generation || d.Status.UpdatedReplicas < 1 || d.Status.AvailableReplicas < 1 {
		return false
	}

	for _, c := range d.Status.Conditions {
		if c.Type == appsv1.DeploymentAvailable {
			return c.Status == corev1.ConditionTrue
		}
	}

	return false
}

// specHash is a stable digest of a desired spec, recorded in
// workload.AnnotationSpecHash so a converged object is not rewritten.
func specHash(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		// Marshalling Kubernetes API types cannot fail; an empty hash only
		// forces an update.
		return ""
	}

	sum := sha256.Sum256(b)

	return hex.EncodeToString(sum[:16]) //nolint:mnd // 128 bits identify a spec.
}

// upsert creates desired, or, when inSync reports drift, applies update to
// the existing object and writes it back with desired's labels and
// annotations merged in. existing is an empty object of desired's type.
func (r *TenantReconciler) upsert(
	ctx context.Context,
	desired, existing client.Object,
	inSync func() bool,
	update func(),
) error {
	err := r.APIReader.Get(ctx, client.ObjectKeyFromObject(desired), existing)
	switch {
	case apierrors.IsNotFound(err):
		if err := r.Create(ctx, desired); err != nil {
			return fmt.Errorf("create: %w", err)
		}

		logf.FromContext(ctx).Info("created tenant object", "kind", fmt.Sprintf("%T", desired),
			"namespace", desired.GetNamespace(), "name", desired.GetName())

		return nil
	case err != nil:
		return fmt.Errorf("get: %w", err)
	}

	if inSync() && containsAll(existing.GetLabels(), desired.GetLabels()) &&
		containsAll(existing.GetAnnotations(), desired.GetAnnotations()) {
		return nil
	}

	update()
	existing.SetLabels(merged(existing.GetLabels(), desired.GetLabels()))
	existing.SetAnnotations(merged(existing.GetAnnotations(), desired.GetAnnotations()))

	if err := r.Update(ctx, existing); err != nil {
		return fmt.Errorf("update: %w", err)
	}

	logf.FromContext(ctx).Info("updated tenant object", "kind", fmt.Sprintf("%T", desired),
		"namespace", desired.GetNamespace(), "name", desired.GetName())

	return nil
}

func containsAll(have, want map[string]string) bool {
	for k, v := range want {
		if got, ok := have[k]; !ok || got != v {
			return false
		}
	}

	return true
}

func merged(base, overlay map[string]string) map[string]string {
	out := maps.Clone(base)
	if out == nil {
		out = map[string]string{}
	}

	maps.Copy(out, overlay)

	return out
}

func withSpecHash(obj client.Object, hash string) {
	obj.SetAnnotations(merged(obj.GetAnnotations(), map[string]string{workload.AnnotationSpecHash: hash}))
}

func (r *TenantReconciler) ensureConfigMap(ctx context.Context, desired *corev1.ConfigMap) error {
	existing := &corev1.ConfigMap{}

	return r.upsert(ctx, desired, existing,
		func() bool {
			return equality.Semantic.DeepEqual(existing.Data, desired.Data) && len(existing.BinaryData) == 0
		},
		func() {
			existing.Data = desired.Data
			existing.BinaryData = nil
		})
}

// ensurePVC creates the claim once. It is never updated or deleted: it
// holds the noise key that keeps client sessions across restarts (SC-9).
// A claim that exists before the operator created it is only adopted
// because ensureNamespace already refused any namespace not created for
// this Tenant UID; anything else in the namespace was written through the
// operator's own RoleBinding (security review 6.4, N7).
func (r *TenantReconciler) ensurePVC(ctx context.Context, desired *corev1.PersistentVolumeClaim) error {
	existing := &corev1.PersistentVolumeClaim{}

	return r.upsert(ctx, desired, existing, func() bool { return true }, func() {})
}

func (r *TenantReconciler) ensureService(ctx context.Context, desired *corev1.Service) error {
	hash := specHash(desired.Spec)
	withSpecHash(desired, hash)

	existing := &corev1.Service{}

	return r.upsert(ctx, desired, existing,
		func() bool { return existing.Annotations[workload.AnnotationSpecHash] == hash },
		func() {
			// clusterIP and other allocated fields are immutable; only the
			// fields the operator owns are replaced.
			existing.Spec.Type = desired.Spec.Type
			existing.Spec.Selector = desired.Spec.Selector
			existing.Spec.Ports = desired.Spec.Ports
		})
}

// ensureDeployment converges the Deployment and returns it as last read or
// written, for the availability check, plus the image its pod template had
// before an update ("" when it was created or not rewritten). The replica
// count is compared besides the spec hash: a scale to 0 that bypassed the
// hash (the suspend fallback, or kubectl scale) must still be undone on
// resume. The image is part of the hashed spec, so an image change always
// rewrites the template and rolls the pod.
func (r *TenantReconciler) ensureDeployment(ctx context.Context, desired *appsv1.Deployment) (*appsv1.Deployment, string, error) {
	hash := specHash(desired.Spec)
	withSpecHash(desired, hash)

	existing := &appsv1.Deployment{}

	var previousImage string

	err := r.upsert(ctx, desired, existing,
		func() bool {
			return existing.Annotations[workload.AnnotationSpecHash] == hash &&
				equality.Semantic.DeepEqual(existing.Spec.Replicas, desired.Spec.Replicas)
		},
		func() {
			previousImage = deploymentImage(existing)
			existing.Spec = desired.Spec
		})
	if err != nil {
		return nil, "", err
	}

	// upsert leaves existing empty when it created desired; Create filled
	// desired from the API server's answer.
	if existing.Name == "" {
		return desired, "", nil
	}

	return existing, previousImage, nil
}

// ensureAllowPolicies converges the tenant's allow NetworkPolicies and
// restores them if they drift, like the default-deny policy.
func (r *TenantReconciler) ensureAllowPolicies(ctx context.Context, namespace string, tenant *tenancyv1alpha1.Tenant) error {
	var errs []error

	for _, desired := range workload.NetworkPolicies(namespace, tenant.Name, r.Instance.Network, tenant.Status.SignIn != nil) {
		existing := &networkingv1.NetworkPolicy{}

		err := r.upsert(ctx, desired, existing,
			func() bool { return equality.Semantic.DeepEqual(existing.Spec, desired.Spec) },
			func() { existing.Spec = desired.Spec })
		if err != nil {
			errs = append(errs, fmt.Errorf("NetworkPolicy %s: %w", desired.Name, err))
		}
	}

	return errors.Join(errs...)
}
