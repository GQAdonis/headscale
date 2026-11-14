package controller

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/testenv"
	"github.com/juanfont/headscale/controlplane/internal/workload"
)

// These tests cover tenant-instance "Per-tenant headscale image" (task 5.1,
// LC-5 oracle) and the L14 allowlist on the fake client.

// secondBuildImage is an override from the default image's repository (so
// allowed by the default allowlist) with a different digest, like the
// second build LC-5 uses.
var secondBuildImage = "localhost/headscale-dev@sha256:" + strings.Repeat("b", 64)

const bravoNS = "tenant-bravo"

// rolloutInterceptor extends kubeletInterceptor: an Update that changes a
// Deployment's image leaves it mid-rollout (as the Deployment controller
// does under Recreate: the old pod is gone, the new one not yet
// available), until the test calls markAvailable. The fake client does not
// manage generation or status itself.
func rolloutInterceptor() interceptor.Funcs {
	funcs := kubeletInterceptor()
	funcs.Update = func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
		d, ok := obj.(*appsv1.Deployment)
		if !ok {
			return c.Update(ctx, obj, opts...)
		}

		old := &appsv1.Deployment{}
		if err := c.Get(ctx, client.ObjectKeyFromObject(d), old); err != nil {
			return err
		}

		if err := c.Update(ctx, d, opts...); err != nil {
			return err
		}

		if deploymentImage(old) == deploymentImage(d) {
			return nil
		}

		// The fake client serves Deployment status as a subresource, so
		// Update ignores status: restart the rollout through it.
		d.Status = appsv1.DeploymentStatus{ObservedGeneration: d.Generation}

		return c.Status().Update(ctx, d)
	}

	return funcs
}

func newRolloutFakeClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()

	scheme, err := testenv.Scheme()
	require.NoError(t, err)

	return fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&tenancyv1alpha1.Tenant{}).
		WithObjects(append([]client.Object{adminSecretFixture()}, objs...)...).
		WithInterceptorFuncs(rolloutInterceptor()).
		Build()
}

func setBravoImage(t *testing.T, c client.Client, image string) {
	t.Helper()

	tenant := getTenant(t, c, "bravo")
	tenant.Spec.HeadscaleImage = image
	require.NoError(t, c.Update(context.Background(), tenant))
}

func imageEvents(t *testing.T, c client.Client, tenant string) []corev1.Event {
	t.Helper()

	list := &corev1.EventList{}
	require.NoError(t, c.List(context.Background(), list, client.InNamespace(DefaultOperatorNamespace)))

	var out []corev1.Event

	for _, e := range list.Items {
		if e.InvolvedObject.Name == tenant && e.Reason == eventReasonImageChanged {
			out = append(out, e)
		}
	}

	return out
}

// reconcileReady reconciles name and requires Ready=True.
func reconcileReady(t *testing.T, r *TenantReconciler, c client.Client, name string) *tenancyv1alpha1.Tenant {
	t.Helper()

	_, err := reconcileTenant(t, r, name)
	require.NoError(t, err)

	tenant := getTenant(t, c, name)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)

	return tenant
}

func TestRolloutComplete(t *testing.T) {
	done := func() *appsv1.Deployment {
		d := workload.Deployment(workload.Params{Tenant: "bravo", Namespace: bravoNS, Image: secondBuildImage})
		d.Generation = 4
		markDeploymentAvailable(d)

		return d
	}

	tests := []struct {
		name     string
		mutate   func(*appsv1.Deployment)
		expected bool
	}{
		{name: "rolled out", mutate: func(*appsv1.Deployment) {}, expected: true},
		{name: "generation not observed", mutate: func(d *appsv1.Deployment) { d.Status.ObservedGeneration = 3 }},
		{name: "no updated replica", mutate: func(d *appsv1.Deployment) { d.Status.UpdatedReplicas = 0 }},
		{name: "not available", mutate: func(d *appsv1.Deployment) { d.Status.AvailableReplicas = 0 }},
		{name: "two available during overlap", mutate: func(d *appsv1.Deployment) { d.Status.AvailableReplicas = 2 }},
		{name: "template has another image", mutate: func(d *appsv1.Deployment) {
			d.Spec.Template.Spec.Containers[0].Image = testHeadscaleImage
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := done()
			tt.mutate(d)
			require.Equal(t, tt.expected, rolloutComplete(d, secondBuildImage))
		})
	}
}

// LC-5 oracle and "Status not reported before rollout completes": the
// override changes only bravo's Deployment; status.headscaleImage follows
// it only after the rollout, with InstanceReady=False/Upgrading meanwhile.
func TestImageOverrideAppliesToOneTenantOnly(t *testing.T) {
	c := newRolloutFakeClient(t, newTenant("alpha"), newTenant("bravo"))
	f := newInstanceFakes(t)
	r := newWiredReconciler(t, c, f)

	require.Equal(t, testHeadscaleImage, reconcileReady(t, r, c, "alpha").Status.HeadscaleImage)
	require.Equal(t, testHeadscaleImage, reconcileReady(t, r, c, "bravo").Status.HeadscaleImage)

	alphaBefore := getDeployment(t, c, alphaNS)

	setBravoImage(t, c, secondBuildImage)

	res, err := reconcileTenant(t, r, "bravo")
	require.NoError(t, err)
	require.Equal(t, instanceProgressRequeue, res.RequeueAfter)

	bravo := getTenant(t, c, "bravo")
	requireCondition(t, bravo, tenancyv1alpha1.ConditionInstanceReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonUpgrading)
	require.Equal(t, testHeadscaleImage, bravo.Status.HeadscaleImage, "the previous image is reported until the rollout completes")
	require.Equal(t, secondBuildImage, deploymentImage(getDeployment(t, c, bravoNS)))
	require.Len(t, imageEvents(t, c, "bravo"), 1, "one ImageChanged event")

	// A further reconcile mid-rollout neither reports the image nor records
	// another event.
	_, err = reconcileTenant(t, r, "bravo")
	require.NoError(t, err)
	require.Equal(t, testHeadscaleImage, getTenant(t, c, "bravo").Status.HeadscaleImage)
	require.Len(t, imageEvents(t, c, "bravo"), 1)

	markAvailable(t, c, bravoNS)
	require.Equal(t, secondBuildImage, reconcileReady(t, r, c, "bravo").Status.HeadscaleImage)

	// alpha is untouched, before and after reconciling it again.
	_, err = reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	alphaAfter := getDeployment(t, c, alphaNS)
	require.Equal(t, alphaBefore.ResourceVersion, alphaAfter.ResourceVersion, "alpha's Deployment is not rewritten")
	require.Equal(t, testHeadscaleImage, deploymentImage(alphaAfter))
	require.Equal(t, testHeadscaleImage, getTenant(t, c, "alpha").Status.HeadscaleImage)
	require.Empty(t, imageEvents(t, c, "alpha"))
}

// "Default fallback": clearing the override rolls bravo back to
// --headscale-image, reported after the rollout.
func TestClearingImageOverrideReturnsToDefault(t *testing.T) {
	c := newRolloutFakeClient(t, newTenant("bravo"))
	f := newInstanceFakes(t)
	r := newWiredReconciler(t, c, f)

	reconcileReady(t, r, c, "bravo")
	setBravoImage(t, c, secondBuildImage)

	_, err := reconcileTenant(t, r, "bravo")
	require.NoError(t, err)
	markAvailable(t, c, bravoNS)
	require.Equal(t, secondBuildImage, reconcileReady(t, r, c, "bravo").Status.HeadscaleImage)

	setBravoImage(t, c, "")

	_, err = reconcileTenant(t, r, "bravo")
	require.NoError(t, err)

	bravo := getTenant(t, c, "bravo")
	requireCondition(t, bravo, tenancyv1alpha1.ConditionInstanceReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonUpgrading)
	require.Equal(t, secondBuildImage, bravo.Status.HeadscaleImage)
	require.Equal(t, testHeadscaleImage, deploymentImage(getDeployment(t, c, bravoNS)))

	markAvailable(t, c, bravoNS)
	require.Equal(t, testHeadscaleImage, reconcileReady(t, r, c, "bravo").Status.HeadscaleImage)
	require.Len(t, imageEvents(t, c, "bravo"), 2)
}

// An override that is not digest-pinned (CEL normally rejects it) or comes
// from a repository outside --allowed-image-repositories (L14) stops the
// instance stage at ConfigInvalid and leaves the Deployment as it was.
func TestRefusedImageOverrideLeavesDeploymentUnchanged(t *testing.T) {
	tests := []struct {
		name    string
		image   string
		allowed []string
	}{
		{name: "unpinned", image: "localhost/headscale-dev:latest"},
		{name: "repository not allowlisted by default", image: "evil.example/headscale@sha256:" + strings.Repeat("d", 64)},
		{name: "sibling repository", image: "localhost/headscale-dev-evil@sha256:" + strings.Repeat("d", 64)},
		{
			name:    "explicit allowlist without the repository",
			image:   secondBuildImage,
			allowed: []string{"ghcr.io/org/"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newRolloutFakeClient(t, newTenant("bravo"))
			f := newInstanceFakes(t)
			r := newWiredReconciler(t, c, f)
			r.Instance.AllowedImageRepositories = tt.allowed

			reconcileReady(t, r, c, "bravo")
			before := getDeployment(t, c, bravoNS)

			setBravoImage(t, c, tt.image)

			res, err := reconcileTenant(t, r, "bravo")
			require.NoError(t, err)
			require.Equal(t, permanentFailureRequeue, res.RequeueAfter)

			bravo := getTenant(t, c, "bravo")
			requireCondition(t, bravo, tenancyv1alpha1.ConditionInstanceReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonConfigInvalid)
			require.Equal(t, testHeadscaleImage, bravo.Status.HeadscaleImage)

			after := getDeployment(t, c, bravoNS)
			require.Equal(t, before.ResourceVersion, after.ResourceVersion, "the Deployment is not rewritten")
			require.Equal(t, testHeadscaleImage, deploymentImage(after))
			require.Empty(t, imageEvents(t, c, "bravo"))
		})
	}
}

// The default image is always allowed, even when the allowlist names
// another repository.
func TestDefaultImageAlwaysAllowed(t *testing.T) {
	c := newRolloutFakeClient(t, newTenant("bravo"))
	f := newInstanceFakes(t)
	r := newWiredReconciler(t, c, f)
	r.Instance.AllowedImageRepositories = []string{"ghcr.io/org/"}

	require.Equal(t, testHeadscaleImage, reconcileReady(t, r, c, "bravo").Status.HeadscaleImage)

	setBravoImage(t, c, testHeadscaleImage)
	require.Equal(t, testHeadscaleImage, reconcileReady(t, r, c, "bravo").Status.HeadscaleImage)
}

// An explicit allowlist admits overrides from the listed repositories.
func TestExplicitAllowlistAdmitsOverride(t *testing.T) {
	other := "ghcr.io/org/headscale:v0.30.0@sha256:" + strings.Repeat("e", 64)

	c := newRolloutFakeClient(t, newTenant("bravo"))
	f := newInstanceFakes(t)
	r := newWiredReconciler(t, c, f)
	r.Instance.AllowedImageRepositories = []string{"ghcr.io/org/"}

	reconcileReady(t, r, c, "bravo")
	setBravoImage(t, c, other)

	_, err := reconcileTenant(t, r, "bravo")
	require.NoError(t, err)
	require.Equal(t, other, deploymentImage(getDeployment(t, c, bravoNS)))

	markAvailable(t, c, bravoNS)
	require.Equal(t, other, reconcileReady(t, r, c, "bravo").Status.HeadscaleImage)
}

// While suspended the template may take the new image, but nothing runs,
// so status.headscaleImage keeps the image that last ran until resume and
// rollout.
func TestImageChangeWhileSuspendedReportedAfterResume(t *testing.T) {
	c := newRolloutFakeClient(t, newTenant("bravo"))
	f := newInstanceFakes(t)
	r := newWiredReconciler(t, c, f)

	reconcileReady(t, r, c, "bravo")

	setSuspend(t, c, "bravo", true)
	_, err := reconcileTenant(t, r, "bravo")
	require.NoError(t, err)

	setBravoImage(t, c, secondBuildImage)
	_, err = reconcileTenant(t, r, "bravo")
	require.NoError(t, err)

	d := getDeployment(t, c, bravoNS)
	require.Equal(t, int32(0), *d.Spec.Replicas)
	require.Equal(t, secondBuildImage, deploymentImage(d))

	bravo := getTenant(t, c, "bravo")
	requireCondition(t, bravo, tenancyv1alpha1.ConditionInstanceReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonSuspended)
	require.Equal(t, testHeadscaleImage, bravo.Status.HeadscaleImage)

	setSuspend(t, c, "bravo", false)
	_, err = reconcileTenant(t, r, "bravo")
	require.NoError(t, err)

	bravo = getTenant(t, c, "bravo")
	requireCondition(t, bravo, tenancyv1alpha1.ConditionInstanceReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonUpgrading)
	require.Equal(t, testHeadscaleImage, bravo.Status.HeadscaleImage)

	markAvailable(t, c, bravoNS)
	require.Equal(t, secondBuildImage, reconcileReady(t, r, c, "bravo").Status.HeadscaleImage)
}
