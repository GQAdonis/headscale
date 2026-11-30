package controller

import (
	"context"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/workload"
)

// Per-tenant headscale image (per-tenant-headscale-version, tenant-instance
// "Per-tenant headscale image").
//
//   - The instance runs spec.headscaleImage when set, otherwise the
//     operator default (--headscale-image). Both must be digest-pinned
//     (workload.ValidateImage); an override must also come from a
//     repository in --allowed-image-repositories (threat model L14). A
//     refused image stops the instance stage at ConfigInvalid before any
//     object is written, so the Deployment keeps running what it ran.
//   - Only the pod template image depends on the field, so no other
//     tenant's Deployment changes. The image is part of the spec hash, so a
//     change rolls the single pod under Recreate.
//   - status.headscaleImage is written only once the rollout of the desired
//     image has completed (rolloutComplete). Until then InstanceReady is
//     False/Upgrading when a different image was running before. A
//     suspended instance (0 replicas) never completes a rollout, so the
//     field keeps its value until the tenant resumes.
//   - Rolling back after a migrating upgrade is not blocked but is
//     unsupported: headscale migrations are forward-only.

// eventReasonImageChanged is recorded when a tenant's Deployment is
// rewritten with a different headscale image.
const eventReasonImageChanged = "ImageChanged"

// allowedImageRepositories is the override allowlist; empty means the
// repository of the operator default image.
func (r *TenantReconciler) allowedImageRepositories() []string {
	if len(r.Instance.AllowedImageRepositories) > 0 {
		return r.Instance.AllowedImageRepositories
	}

	return []string{workload.ImageRepository(r.Instance.Image)}
}

// desiredImage resolves the tenant's headscale image and validates it. The
// default image is always allowed; an override must be digest-pinned and
// come from an allowlisted repository.
func (r *TenantReconciler) desiredImage(tenant *tenancyv1alpha1.Tenant) (string, error) {
	if err := workload.ValidateImage(r.Instance.Image); err != nil {
		return "", fmt.Errorf("--headscale-image: %w", err)
	}

	override := tenant.Spec.HeadscaleImage
	if override == "" || override == r.Instance.Image {
		return r.Instance.Image, nil
	}

	if err := workload.ValidateImage(override); err != nil {
		return "", fmt.Errorf("spec.headscaleImage: %w", err)
	}

	if !workload.RepositoryAllowed(override, r.allowedImageRepositories()) {
		return "", fmt.Errorf("spec.headscaleImage: %w: repository %q (allowed: %q)",
			workload.ErrImageRepositoryNotAllowed, workload.ImageRepository(override), r.allowedImageRepositories())
	}

	return override, nil
}

// deploymentImage is the headscale container image of a Deployment's pod
// template, or "" when there is none.
func deploymentImage(d *appsv1.Deployment) string {
	for _, c := range d.Spec.Template.Spec.Containers {
		if c.Name == workload.ContainerName {
			return c.Image
		}
	}

	return ""
}

// rolloutComplete reports whether d runs image on its single replica: the
// Deployment controller has observed the current spec, the one replica is
// updated and available, and the pod template carries image.
func rolloutComplete(d *appsv1.Deployment, image string) bool {
	return d.Status.ObservedGeneration >= d.Generation &&
		d.Status.UpdatedReplicas == 1 &&
		d.Status.AvailableReplicas == 1 &&
		deploymentImage(d) == image
}

// upgradingInstance is the instance stage result while a new image rolls
// out over a previously running one.
func upgradingInstance(namespace, from, to string) stageResult {
	return stageResult{
		reason: tenancyv1alpha1.ReasonUpgrading,
		message: fmt.Sprintf("Deployment %s/%s is rolling out %s; status.headscaleImage stays %s until the rollout completes",
			namespace, workload.DeploymentName, to, from),
		requeueAfter: instanceProgressRequeue,
	}
}

// recordImageChange records an ImageChanged Event about the Tenant. It
// writes the same shape and namespace as delete.go's recordEvent (the
// operator namespace, where the Role grants events create), with action
// Upgrade. Failure to write an event is logged, never fatal.
func (r *TenantReconciler) recordImageChange(ctx context.Context, tenant *tenancyv1alpha1.Tenant, from, to string) {
	now := metav1.NewTime(r.now())
	event := &corev1.Event{
		ObjectMeta: metav1.ObjectMeta{
			GenerateName: tenant.Name + ".",
			Namespace:    r.operatorServiceAccount().Namespace,
		},
		// The API server refuses a core/v1 Event (no eventTime) whose
		// involvedObject.namespace differs from its own namespace unless
		// the event is in default, so the cluster-scoped Tenant is
		// referenced in the operator namespace the event lives in.
		InvolvedObject: corev1.ObjectReference{
			APIVersion: tenancyv1alpha1.GroupVersion.String(),
			Kind:       "Tenant",
			Namespace:  r.operatorServiceAccount().Namespace,
			Name:       tenant.Name,
			UID:        tenant.UID,
		},
		Type:                corev1.EventTypeNormal,
		Reason:              eventReasonImageChanged,
		Message:             fmt.Sprintf("headscale image changed from %s to %s", from, to),
		Source:              corev1.EventSource{Component: "controlplane-operator"},
		ReportingController: "tenancy.know-me.tools/controlplane-operator",
		ReportingInstance:   "controlplane-operator",
		Action:              "Upgrade",
		FirstTimestamp:      now,
		LastTimestamp:       now,
		Count:               1,
	}

	if err := r.Create(ctx, event); err != nil {
		logf.FromContext(ctx).Error(err, "record tenant event", "reason", eventReasonImageChanged)
	}
}
