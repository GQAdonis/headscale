package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	gatewayv1 "sigs.k8s.io/gateway-api/apis/v1"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/fakeheadscale"
	"github.com/juanfont/headscale/controlplane/internal/podexec"
	"github.com/juanfont/headscale/controlplane/internal/workload"
)

// testHeadscaleImage has the shape of the image the e2e harness builds
// from this tree; the digest is not a real image.
const testHeadscaleImage = "localhost/headscale-dev@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// testInstanceConfig is a valid instance configuration for tests.
func testInstanceConfig() InstanceConfig {
	return InstanceConfig{
		Image:                testHeadscaleImage,
		Network:              workload.DefaultNetworkConfig("controlplane-system"),
		APIKeyExpiration:     DefaultAPIKeyExpiration,
		PreAuthKeyExpiration: DefaultPreAuthKeyExpiration,
	}
}

// fakeExecutor stands in for pods/exec. For `headscale apikeys create` it
// mints a key on the fake instance of the pod's namespace and prints it the
// way `--output json` does (a JSON string).
type fakeExecutor struct {
	hs *fakeheadscale.Server

	mu    sync.Mutex
	calls []podexec.Request
	err   error
	// stdout, when set, replaces the minted output (for parser failures).
	stdout []byte
	// hang, when set, makes Exec block until its context ends, like a
	// stuck exec stream.
	hang bool
}

func (f *fakeExecutor) Exec(ctx context.Context, req podexec.Request) (podexec.Result, error) {
	f.mu.Lock()
	hang := f.hang
	f.mu.Unlock()

	if hang {
		<-ctx.Done()

		f.mu.Lock()
		f.calls = append(f.calls, req)
		f.mu.Unlock()

		return podexec.Result{}, ctx.Err()
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	f.calls = append(f.calls, req)

	if f.err != nil {
		return podexec.Result{}, f.err
	}

	if f.stdout != nil {
		return podexec.Result{Stdout: f.stdout}, nil
	}

	if !slices.Equal(req.Command[:3], []string{"headscale", "apikeys", "create"}) {
		return podexec.Result{}, errors.New("fake exec: unexpected command")
	}

	out, err := json.MarshalIndent(f.hs.MintAPIKey(req.Namespace), "", "\t")
	if err != nil {
		return podexec.Result{}, err
	}

	return podexec.Result{Stdout: append(out, '\n')}, nil
}

func (f *fakeExecutor) Calls() []podexec.Request {
	f.mu.Lock()
	defer f.mu.Unlock()

	return slices.Clone(f.calls)
}

func (f *fakeExecutor) setErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.err = err
}

// instanceFakes are the fakes behind one reconciler's instance stages.
type instanceFakes struct {
	hs   *fakeheadscale.Server
	exec *fakeExecutor
	now  time.Time
}

func newInstanceFakes(t *testing.T) *instanceFakes {
	t.Helper()

	hs := fakeheadscale.New()
	t.Cleanup(hs.Close)

	return &instanceFakes{hs: hs, exec: &fakeExecutor{hs: hs}, now: time.Now()}
}

// wire points r's instance stages at the fakes. Several reconcilers wired
// to the same fakes model an operator restart against the same instances.
func (f *instanceFakes) wire(r *TenantReconciler) {
	r.Instance = testInstanceConfig()
	r.Executor = f.exec
	r.InstanceURL = f.hs.BaseURL
	r.HTTPClient = f.hs.Client()
}

// markDeploymentAvailable sets the status a Deployment controller and
// kubelet would report for one available replica.
func markDeploymentAvailable(d *appsv1.Deployment) {
	d.Status = appsv1.DeploymentStatus{
		ObservedGeneration: d.Generation,
		Replicas:           1,
		UpdatedReplicas:    1,
		ReadyReplicas:      1,
		AvailableReplicas:  1,
		Conditions: []appsv1.DeploymentCondition{{
			Type:   appsv1.DeploymentAvailable,
			Status: corev1.ConditionTrue,
			Reason: "MinimumReplicasAvailable",
		}},
	}
}

// simulatedPod is the pod the Deployment would run, without status.
func simulatedPod(d *appsv1.Deployment) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      d.Name + "-sim",
			Namespace: d.Namespace,
			Labels:    d.Spec.Template.Labels,
		},
		Spec: *d.Spec.Template.Spec.DeepCopy(),
	}
}

func markPodReady(p *corev1.Pod) {
	p.Status = corev1.PodStatus{
		Phase:      corev1.PodRunning,
		Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
	}
}

// kubeletInterceptor makes the fake client behave as if a Deployment
// controller and kubelet ran: a created Deployment is immediately
// available with one Ready pod. It also behaves as the Gateway
// controller (gatewayInterceptor).
func kubeletInterceptor() interceptor.Funcs {
	return interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if route, ok := obj.(*gatewayv1.HTTPRoute); ok {
				markRouteAccepted(route)

				return c.Create(ctx, route, opts...)
			}

			d, ok := obj.(*appsv1.Deployment)
			if !ok {
				return c.Create(ctx, obj, opts...)
			}

			markDeploymentAvailable(d)

			if err := c.Create(ctx, d, opts...); err != nil {
				return err
			}

			pod := simulatedPod(d)
			markPodReady(pod)

			return c.Create(ctx, pod)
		},
	}
}

// runFakeKubelet does the same against envtest's API server, which runs no
// controllers: every operator-managed Deployment gets a Ready pod (created
// under the namespace's restricted Pod Security admission, so a
// non-compliant pod template fails here) and an available status.
func runFakeKubelet(ctx context.Context, c client.Client) {
	ticker := time.NewTicker(envTick)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		list := &appsv1.DeploymentList{}
		if err := c.List(ctx, list, client.MatchingLabels{tenancyv1alpha1.LabelManagedBy: tenancyv1alpha1.ManagedByValue}); err != nil {
			continue
		}

		for i := range list.Items {
			d := &list.Items[i]
			if deploymentAvailable(d) {
				continue
			}

			if err := ensureSimulatedPod(ctx, c, d); err != nil {
				fmt.Println("fake kubelet:", err) //nolint:forbidigo // test diagnostics.

				continue
			}

			markDeploymentAvailable(d)

			if err := c.Status().Update(ctx, d); err != nil {
				fmt.Println("fake kubelet: deployment status:", err) //nolint:forbidigo // test diagnostics.
			}
		}
	}
}

func ensureSimulatedPod(ctx context.Context, c client.Client, d *appsv1.Deployment) error {
	sa := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: d.Namespace}}
	if err := c.Create(ctx, sa); err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("service account: %w", err)
	}

	pod := simulatedPod(d)
	if err := c.Create(ctx, pod); err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("create pod: %w", err)
	}

	if err := c.Get(ctx, client.ObjectKeyFromObject(pod), pod); err != nil {
		return fmt.Errorf("get pod: %w", err)
	}

	if podReady(pod) {
		return nil
	}

	markPodReady(pod)

	if err := c.Status().Update(ctx, pod); err != nil {
		return fmt.Errorf("pod status: %w", err)
	}

	return nil
}

// requireNoSecretValues fails if any value appears in the tenant's status
// (as served), in logs, or in condition messages.
func requireNoSecretValues(t *testing.T, tenant *tenancyv1alpha1.Tenant, logs string, values ...string) {
	t.Helper()

	raw, err := json.Marshal(tenant.Status)
	require.NoError(t, err)

	for _, v := range values {
		require.NotEmpty(t, v)
		require.NotContains(t, string(raw), v, "status must not contain a key value")
		require.NotContains(t, logs, v, "logs must not contain a key value")
	}
}
