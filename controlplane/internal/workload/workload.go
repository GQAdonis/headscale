// Package workload builds the Kubernetes objects of one tenant's headscale
// instance: ConfigMap, PersistentVolumeClaim, Deployment, Service and the
// allow NetworkPolicies next to the namespace's default-deny policy.
//
// Builders are pure. The reconciler (internal/controller) creates them and
// keeps them converged. No object gets an owner reference: a Tenant is held
// by a finalizer and deletion is unsupported, and garbage collection must
// never be able to remove tenant state (the PVC holds the noise key).
package workload

import (
	"errors"
	"fmt"
	"maps"
	"regexp"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/hsconfig"
)

// Object names inside tenant-<name>. Changes 4 (HTTPRoute backend) and 5
// (/verify fan-out) address the instance as Service ServiceName on port
// PortNameHTTP.
const (
	ConfigMapName  = "headscale-config"
	PVCName        = "headscale-data"
	DeploymentName = "headscale"
	ServiceName    = "headscale"
	ContainerName  = "headscale"

	// SignInSecretName is the Secret an administrator creates with the
	// tenant's sign-in client secret. The operator only reads it.
	SignInSecretName = "headscale-oidc" //nolint:gosec // G101: a name, not a credential.
	// SignInActiveSecretName is the operator's copy of the one secret in
	// use, which the pod mounts. An administrator's edit or deletion of
	// headscale-oidc can therefore not stop a pod from starting, and adding
	// the next service's secret there restarts nothing.
	SignInActiveSecretName = "headscale-signin" //nolint:gosec // G101: a name, not a credential.

	PortNameHTTP    = "http"
	PortNameMetrics = "metrics"
)

// Labels and annotations.
const (
	// LabelAppName is the standard name label. Tenant pods carry
	// LabelAppName=AppName plus the tenant label; the dev Postgres
	// NetworkPolicy and the monitoring component match on them.
	LabelAppName = "app.kubernetes.io/name"
	AppName      = "headscale"
	// LabelMetricsTenant is the plain `tenant` label on the Service
	// (decision 6a); the ServiceMonitor relabels it into the scraped
	// series' tenant label.
	LabelMetricsTenant = "tenant"

	// AnnotationConfigHash on the pod template rolls the pod when the
	// rendered config changes; headscale reads it only at start.
	AnnotationConfigHash = "tenancy.know-me.tools/config-hash"
	// AnnotationSpecHash records the hash of the desired spec the operator
	// last applied, so a converged object is not rewritten.
	AnnotationSpecHash = "tenancy.know-me.tools/spec-hash"
	// AnnotationSignInSecretVersion on the pod template rolls the pod when
	// the client secret in use changes.
	AnnotationSignInSecretVersion = "tenancy.know-me.tools/signin-secret-version"
	// AnnotationSignInRestartedAt on the pod template restarts an instance
	// that started while its sign-in service was unreachable.
	AnnotationSignInRestartedAt = "tenancy.know-me.tools/signin-restarted-at"
)

// Pod identity inside the image. The official image is distroless with
// User 0; the pod overrides it so the restricted Pod Security profile holds.
const (
	runAsID   int64 = 65532
	fsGroupID int64 = 65532
)

// DefaultStorageSize holds the noise key (a few hundred bytes); the
// database is Postgres.
var DefaultStorageSize = resource.MustParse("64Mi")

var (
	// ErrImageNotPinned means the image reference has no sha256 digest.
	ErrImageNotPinned = errors.New("headscale image must be pinned by digest (<repo>[:tag]@sha256:<64 hex>)")

	imageDigestPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._/:-]*@sha256:[a-f0-9]{64}$`)
)

// ValidateImage requires an image reference pinned by sha256 digest.
func ValidateImage(image string) error {
	if !imageDigestPattern.MatchString(image) {
		return fmt.Errorf("%w: %q", ErrImageNotPinned, image)
	}

	return nil
}

// Params are the inputs for one tenant's workload.
type Params struct {
	Tenant    string
	Namespace string
	// Image must pass ValidateImage.
	Image string
	// Rendered is the tenant configuration (hsconfig.Render).
	Rendered hsconfig.Rendered
	// StorageSize is the PVC request; zero means DefaultStorageSize.
	StorageSize resource.Quantity
	// StorageClassName selects the PVC storage class; empty means the
	// cluster default.
	StorageClassName string
	// DatabaseSecretName is the Secret consumed with envFrom (headscale-db).
	DatabaseSecretName string
	// Suspended renders the Deployment with 0 replicas (spec.suspend). Every
	// other object, the PVC included, is unchanged, so resuming brings back
	// the same noise key and database.
	Suspended bool
	// SignInSecret mounts the sign-in client secret; nil means sign-in is
	// off.
	SignInSecret *SignInSecret
}

// SignInSecret refers to the client secret in Secret SignInActiveSecretName.
type SignInSecret struct {
	// Version is that Secret's resourceVersion.
	Version string
	// RestartedAt changes when the operator asks for a restart.
	RestartedAt string
}

// CommonLabels are on every object built here.
func CommonLabels(tenant string) map[string]string {
	return map[string]string{
		tenancyv1alpha1.LabelTenant:    tenant,
		tenancyv1alpha1.LabelManagedBy: tenancyv1alpha1.ManagedByValue,
		LabelAppName:                   AppName,
	}
}

// SelectorLabels select the tenant's headscale pod. The exec bootstrap and
// the Service use them.
func SelectorLabels(tenant string) map[string]string {
	return map[string]string{
		LabelAppName:                AppName,
		tenancyv1alpha1.LabelTenant: tenant,
	}
}

func objectMeta(name string, p Params) metav1.ObjectMeta {
	return metav1.ObjectMeta{Name: name, Namespace: p.Namespace, Labels: CommonLabels(p.Tenant)}
}

// ConfigMap holds config.yaml and derp.yaml. It carries no credentials.
func ConfigMap(p Params) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: objectMeta(ConfigMapName, p),
		Data:       p.Rendered.Files(),
	}
}

// PersistentVolumeClaim holds /var/lib/headscale (the noise private key).
// It is created once and never updated or deleted by the operator.
func PersistentVolumeClaim(p Params) *corev1.PersistentVolumeClaim {
	size := p.StorageSize
	if size.IsZero() {
		size = DefaultStorageSize
	}

	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: objectMeta(PVCName, p),
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: size},
			},
		},
	}

	if p.StorageClassName != "" {
		pvc.Spec.StorageClassName = &p.StorageClassName
	}

	return pvc
}

// Service exposes http (8080) and metrics (9090). It carries the plain
// tenant label and Prometheus scrape annotations (decision 6a).
func Service(p Params) *corev1.Service {
	meta := objectMeta(ServiceName, p)
	meta.Labels[LabelMetricsTenant] = p.Tenant
	meta.Annotations = map[string]string{
		"prometheus.io/scrape": "true",
		"prometheus.io/port":   fmt.Sprint(hsconfig.MetricsPort),
		"prometheus.io/path":   "/metrics",
	}

	return &corev1.Service{
		ObjectMeta: meta,
		Spec: corev1.ServiceSpec{
			Type:     corev1.ServiceTypeClusterIP,
			Selector: SelectorLabels(p.Tenant),
			Ports: []corev1.ServicePort{
				{
					Name:       PortNameHTTP,
					Port:       hsconfig.HTTPPort,
					TargetPort: intstr.FromString(PortNameHTTP),
					Protocol:   corev1.ProtocolTCP,
				},
				{
					Name:       PortNameMetrics,
					Port:       hsconfig.MetricsPort,
					TargetPort: intstr.FromString(PortNameMetrics),
					Protocol:   corev1.ProtocolTCP,
				},
			},
		},
	}
}

// PodLabels are the pod template labels: selector labels plus the common
// ones.
func PodLabels(tenant string) map[string]string {
	labels := CommonLabels(tenant)
	maps.Copy(labels, SelectorLabels(tenant))

	return labels
}
