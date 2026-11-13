package controller

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-logr/logr/funcr"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/headscaleapi"
	"github.com/juanfont/headscale/controlplane/internal/hsconfig"
	"github.com/juanfont/headscale/controlplane/internal/naming"
	"github.com/juanfont/headscale/controlplane/internal/testenv"
	"github.com/juanfont/headscale/controlplane/internal/workload"
)

const alphaNS = "tenant-alpha"

// logCapture returns a context whose logger records everything, at every
// verbosity, into the returned buffer.
func logCapture() (context.Context, *bytes.Buffer) {
	var logs bytes.Buffer

	logger := funcr.New(func(prefix, args string) {
		logs.WriteString(prefix + " " + args + "\n")
	}, funcr.Options{Verbosity: 10})

	return logf.IntoContext(context.Background(), logger), &logs
}

func reconcileCtx(t *testing.T, ctx context.Context, r *TenantReconciler, name string) (ctrl.Result, error) {
	t.Helper()

	return r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: name}})
}

func newWiredReconciler(t *testing.T, c client.Client, f *instanceFakes) *TenantReconciler {
	t.Helper()

	r := newBareReconciler(t, c)
	f.wire(r)

	return r
}

func getSecret(t *testing.T, c client.Client, name string) *corev1.Secret {
	t.Helper()

	s := &corev1.Secret{}
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Namespace: alphaNS, Name: name}, s))

	return s
}

func secretAbsent(t *testing.T, c client.Client, name string) bool {
	t.Helper()

	err := c.Get(context.Background(), types.NamespacedName{Namespace: alphaNS, Name: name}, &corev1.Secret{})

	return apierrors.IsNotFound(err)
}

func adminKeyWorks(t *testing.T, f *instanceFakes, key string) bool {
	t.Helper()

	api, err := headscaleapi.New(f.hs.BaseURL(alphaNS), key, f.hs.Client())
	require.NoError(t, err)

	return api.Health(context.Background()) == nil
}

// Spec "Admin API key bootstrap / First bootstrap", "Tenant user and
// pre-auth key / Pre-auth key issued", "Tenant readiness" and "Secrets are
// never exposed", on the fake client.
func TestInstanceFirstBootstrap(t *testing.T) {
	ctx, logs := logCapture()
	c := newFakeClient(t, newTenant("alpha"))
	f := newInstanceFakes(t)
	r := newWiredReconciler(t, c, f)

	res, err := reconcileCtx(t, ctx, r, "alpha")
	require.NoError(t, err)
	require.Zero(t, res.RequeueAfter)

	tenant := getTenant(t, c, "alpha")
	for _, cond := range []string{
		tenancyv1alpha1.ConditionDatabaseReady,
		tenancyv1alpha1.ConditionInstanceReady,
		tenancyv1alpha1.ConditionAdminKeyReady,
		tenancyv1alpha1.ConditionPreAuthKeyReady,
		tenancyv1alpha1.ConditionReady,
	} {
		requireCondition(t, tenant, cond, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
	}

	require.Equal(t, "alpha.know-me.tools", tenant.Status.Hostname)
	require.Equal(t, AdminKeySecretName, tenant.Status.AdminKeySecret)
	require.Equal(t, PreAuthKeySecretName, tenant.Status.PreAuthKeySecret)

	// Exactly one exec, of `headscale apikeys create`, in the tenant's own
	// pod and namespace.
	calls := f.exec.Calls()
	require.Len(t, calls, 1)
	require.Equal(t, alphaNS, calls[0].Namespace)
	require.Equal(t, "headscale-sim", calls[0].Pod)
	require.Equal(t, workload.ContainerName, calls[0].Container)
	require.Equal(t, []string{"headscale", "apikeys", "create", "--expiration", "90d", "--output", "json"}, calls[0].Command)

	admin := getSecret(t, c, AdminKeySecretName)
	adminKey := string(admin.Data[AdminKeySecretKey])
	require.True(t, adminKeyWorks(t, f, adminKey), "the stored admin key must be accepted")
	require.Equal(t, "alpha", admin.Labels[tenancyv1alpha1.LabelTenant])
	require.Empty(t, admin.OwnerReferences)

	pre := getSecret(t, c, PreAuthKeySecretName)
	preKey := string(pre.Data[PreAuthKeySecretKey])
	require.Equal(t, f.hs.PreAuthKeyValues(alphaNS), []string{preKey})
	require.Equal(t, "https://alpha.know-me.tools", string(pre.Data[LoginServerSecretKey]))
	require.NotEmpty(t, pre.Annotations[AnnotationPreAuthKeyID])
	require.NotEmpty(t, pre.Annotations[AnnotationPreAuthKeyExpires])

	for _, v := range pre.Annotations {
		require.NotContains(t, v, preKey, "annotations are not secret and must not hold the key")
	}

	require.Equal(t, []string{"alpha"}, f.hs.Users(alphaNS))

	// The key is single-use and not ephemeral.
	api, err := headscaleapi.New(f.hs.BaseURL(alphaNS), adminKey, f.hs.Client())
	require.NoError(t, err)
	k, found, err := api.FindPreAuthKey(context.Background(), pre.Annotations[AnnotationPreAuthKeyID])
	require.NoError(t, err)
	require.True(t, found)
	require.False(t, k.Reusable)
	require.False(t, k.Ephemeral)

	require.Contains(t, logs.String(), "minted admin API key", "the logger must have been used for this check to mean anything")
	requireNoSecretValues(t, tenant, logs.String(), adminKey, preKey)
}

// Spec "Tenant workload / Workload objects" and "Rendered tenant
// configuration / No credentials in the ConfigMap".
func TestInstanceWorkloadObjects(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	r := newReconciler(t, c)

	_, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	ctx := context.Background()
	key := func(name string) types.NamespacedName { return types.NamespacedName{Namespace: alphaNS, Name: name} }

	cm := &corev1.ConfigMap{}
	require.NoError(t, c.Get(ctx, key(workload.ConfigMapName), cm))
	require.Contains(t, cm.Data[hsconfig.ConfigFileName], "server_url: https://alpha.know-me.tools")
	require.Contains(t, cm.Data[hsconfig.ConfigFileName], "base_domain: alpha.ts.know-me.tools")
	require.Contains(t, cm.Data[hsconfig.ConfigFileName], "v4: "+getTenant(t, c, "alpha").Status.IPv4Prefix)

	db := getSecret(t, c, DatabaseSecretName)
	for name, body := range cm.Data {
		require.NotContains(t, body, string(db.Data[DatabaseKeyPass]), "%s must not hold the database password", name)
		require.NotContains(t, body, string(db.Data[DatabaseKeyHost]), "%s must not hold database settings", name)
	}

	pvc := &corev1.PersistentVolumeClaim{}
	require.NoError(t, c.Get(ctx, key(workload.PVCName), pvc))

	d := &appsv1.Deployment{}
	require.NoError(t, c.Get(ctx, key(workload.DeploymentName), d))
	require.Equal(t, int32(1), *d.Spec.Replicas)
	require.Equal(t, appsv1.RecreateDeploymentStrategyType, d.Spec.Strategy.Type)
	require.True(t, *d.Spec.Template.Spec.SecurityContext.RunAsNonRoot)
	require.Contains(t, d.Spec.Template.Spec.Containers[0].Image, "@sha256:")
	require.Equal(t, DatabaseSecretName, d.Spec.Template.Spec.Containers[0].EnvFrom[0].SecretRef.Name)

	svc := &corev1.Service{}
	require.NoError(t, c.Get(ctx, key(workload.ServiceName), svc))
	require.Equal(t, "alpha", svc.Labels["tenant"])

	for _, name := range []string{workload.PolicyAllowHTTP, workload.PolicyAllowMetrics, workload.PolicyAllowEgress, DefaultDenyPolicyName} {
		require.NoError(t, c.Get(ctx, key(name), &networkingv1.NetworkPolicy{}), name)
	}
}

// Spec "Idempotent reconcile / Operator restart": reconciling a Ready
// tenant again, and from a restarted operator, creates no users, keys or
// Secrets and rewrites nothing.
func TestInstanceReconcileIsIdempotent(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	f := newInstanceFakes(t)
	first := newWiredReconciler(t, c, f)

	_, err := reconcileTenant(t, first, "alpha")
	require.NoError(t, err)

	ctx := context.Background()
	snapshot := func() map[string]string {
		out := map[string]string{}

		for _, obj := range []client.Object{
			&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: AdminKeySecretName}},
			&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: PreAuthKeySecretName}},
			&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: workload.ConfigMapName}},
			&corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: workload.PVCName}},
			&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: workload.DeploymentName}},
			&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: workload.ServiceName}},
		} {
			require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: alphaNS, Name: obj.GetName()}, obj))
			out[obj.GetName()] = obj.GetResourceVersion()
		}

		return out
	}

	before := snapshot()
	adminBefore := string(getSecret(t, c, AdminKeySecretName).Data[AdminKeySecretKey])
	preBefore := string(getSecret(t, c, PreAuthKeySecretName).Data[PreAuthKeySecretKey])

	// The same operator, then a restarted one sharing nothing in memory.
	_, err = reconcileTenant(t, first, "alpha")
	require.NoError(t, err)

	restarted := newWiredReconciler(t, c, f)
	_, err = reconcileTenant(t, restarted, "alpha")
	require.NoError(t, err)

	require.Equal(t, before, snapshot(), "a converged tenant must not be rewritten")
	require.Equal(t, adminBefore, string(getSecret(t, c, AdminKeySecretName).Data[AdminKeySecretKey]))
	require.Equal(t, preBefore, string(getSecret(t, c, PreAuthKeySecretName).Data[PreAuthKeySecretKey]))

	calls := f.hs.Calls(alphaNS)
	require.Len(t, f.exec.Calls(), 1, "no further API key may be minted")
	require.Equal(t, 1, calls.MintedAPIKeys)
	require.Equal(t, 1, calls.CreateUser)
	require.Equal(t, 1, calls.CreatePreAuthKey)
	require.Equal(t, []string{"alpha"}, f.hs.Users(alphaNS))
	requireCondition(t, getTenant(t, c, "alpha"), tenancyv1alpha1.ConditionReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
}

// SC-9 support: an instance restart (pod replaced) changes nothing the
// operator owns. The PVC that holds the noise key is never recreated and
// no re-registration material (pre-auth key) is minted.
func TestInstancePodRestartKeepsState(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	f := newInstanceFakes(t)
	r := newWiredReconciler(t, c, f)

	_, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	ctx := context.Background()
	pvc := &corev1.PersistentVolumeClaim{}
	require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: alphaNS, Name: workload.PVCName}, pvc))
	uid := pvc.UID

	// The pod is deleted and replaced.
	pod := &corev1.Pod{}
	require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: alphaNS, Name: "headscale-sim"}, pod))
	require.NoError(t, c.Delete(ctx, pod))

	replacement := pod.DeepCopy()
	replacement.ResourceVersion = ""
	replacement.Name = "headscale-replacement"
	require.NoError(t, c.Create(ctx, replacement))

	_, err = reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: alphaNS, Name: workload.PVCName}, pvc))
	require.Equal(t, uid, pvc.UID, "the PVC holding the noise key must survive")
	require.Equal(t, 1, f.hs.Calls(alphaNS).CreatePreAuthKey)
	require.Len(t, f.exec.Calls(), 1)
}

// Spec "Admin API key bootstrap / Revoked key re-minted".
func TestAdminKeyReMintedOn401(t *testing.T) {
	ctx, logs := logCapture()
	c := newFakeClient(t, newTenant("alpha"))
	f := newInstanceFakes(t)
	r := newWiredReconciler(t, c, f)

	_, err := reconcileCtx(t, ctx, r, "alpha")
	require.NoError(t, err)

	oldKey := string(getSecret(t, c, AdminKeySecretName).Data[AdminKeySecretKey])
	f.hs.RevokeAPIKeys(alphaNS)

	_, err = reconcileCtx(t, ctx, r, "alpha")
	require.NoError(t, err)

	newKey := string(getSecret(t, c, AdminKeySecretName).Data[AdminKeySecretKey])
	require.NotEqual(t, oldKey, newKey)
	require.True(t, adminKeyWorks(t, f, newKey))
	require.Len(t, f.exec.Calls(), 2)
	require.Equal(t, 1, f.hs.Calls(alphaNS).CreatePreAuthKey, "re-minting the admin key must not touch the pre-auth key")

	tenant := getTenant(t, c, "alpha")
	requireCondition(t, tenant, tenancyv1alpha1.ConditionReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
	require.Contains(t, logs.String(), "rejected (401)")
	requireNoSecretValues(t, tenant, logs.String(), oldKey, newKey)
}

// A failure other than 401 never re-mints: the stored key stays.
func TestAdminKeyKeptWhenInstanceUnreachable(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	f := newInstanceFakes(t)
	r := newWiredReconciler(t, c, f)

	_, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	key := string(getSecret(t, c, AdminKeySecretName).Data[AdminKeySecretKey])

	r.InstanceURL = func(string) string { return "http://127.0.0.1:1" } // connection refused

	_, err = reconcileTenant(t, r, "alpha")
	require.Error(t, err, "transient failures are retried with backoff")

	tenant := getTenant(t, c, "alpha")
	requireCondition(t, tenant, tenancyv1alpha1.ConditionAdminKeyReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonInstanceUnreachable)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonStageFailed)
	require.Equal(t, key, string(getSecret(t, c, AdminKeySecretName).Data[AdminKeySecretKey]))
	require.Len(t, f.exec.Calls(), 1)
}

func TestAdminKeyExecFailure(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	f := newInstanceFakes(t)
	f.exec.setErr(errors.New("command terminated with exit code 1"))
	r := newWiredReconciler(t, c, f)

	_, err := reconcileTenant(t, r, "alpha")
	require.Error(t, err)

	tenant := getTenant(t, c, "alpha")
	requireCondition(t, tenant, tenancyv1alpha1.ConditionAdminKeyReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonAdminKeyBootstrapFailed)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionPreAuthKeyReady, metav1.ConditionUnknown, tenancyv1alpha1.ReasonPending)
	require.True(t, secretAbsent(t, c, AdminKeySecretName))
	require.Empty(t, tenant.Status.PreAuthKeySecret)
}

// Unparseable CLI output never reaches status or logs.
func TestAdminKeyUnparseableOutputNotExposed(t *testing.T) {
	ctx, logs := logCapture()
	c := newFakeClient(t, newTenant("alpha"))
	f := newInstanceFakes(t)
	f.exec.stdout = []byte("Error: secret-looking-output-0123456789\n")
	r := newWiredReconciler(t, c, f)

	res, err := reconcileCtx(t, ctx, r, "alpha")
	require.NoError(t, err)
	require.Equal(t, permanentFailureRequeue, res.RequeueAfter)

	tenant := getTenant(t, c, "alpha")
	requireCondition(t, tenant, tenancyv1alpha1.ConditionAdminKeyReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonAdminKeyBootstrapFailed)
	requireNoSecretValues(t, tenant, logs.String(), "secret-looking-output-0123456789")
}

// The parser accepts the recorded output of the pinned image.
//
// testdata/apikeys-create-output-json.txt is the stdout of
// `headscale apikeys create --expiration 90d --output json`, reconstructed
// from the CLI source (cmd/headscale/cli/api_key.go prints the key with
// json.MarshalIndent) and the key format in hscontrol/db/secret.go
// (hskey-api-<12 hex>-<64 hex>). The key is a fixture. Replace it with a
// capture from the pinned image at the boundary run.
func TestParseAPIKeyRecordedOutput(t *testing.T) {
	out, err := os.ReadFile(filepath.Join("testdata", "apikeys-create-output-json.txt"))
	require.NoError(t, err)

	key, err := parseAPIKey(out)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(key, "hskey-api-"))
	require.NotContains(t, key, `"`)
}

func TestParseAPIKey(t *testing.T) {
	const key = "hskey-api-0123456789ab-0f1e2d3c4b5a69788796a5b4c3d2e1f00f1e2d3c4b5a69788796a5b4c3d2e1f0"

	tests := []struct {
		name    string
		stdout  string
		want    string
		wantErr bool
	}{
		{name: "json string", stdout: `"` + key + `"` + "\n", want: key},
		{name: "bare key", stdout: key + "\n", want: key},
		{name: "log lines before", stdout: "2026-11-11T00:00:00Z WRN no config file found\n\"" + key + "\"\n", want: key},
		{name: "legacy format", stdout: `"abcdefg.0123456789abcdef0123"`, want: "abcdefg.0123456789abcdef0123"},
		{name: "empty", stdout: "", wantErr: true},
		{name: "error text", stdout: "Error: connecting to headscale: dial unix\n", wantErr: true},
		{name: "json object", stdout: `{"apiKey":"` + key + `"}`, wantErr: true},
		{name: "broken json", stdout: `"` + key, wantErr: true},
		{name: "key with spaces", stdout: `"hskey-api-0123456789ab- spaces here"`, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseAPIKey([]byte(tt.stdout))
			if tt.wantErr {
				require.ErrorIs(t, err, errAPIKeyOutput)

				if tt.stdout != "" {
					require.NotContains(t, err.Error(), strings.TrimSpace(tt.stdout), "errors must not echo output")
				}

				return
			}

			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}
}

// Pre-auth key rotation rule (decidePreAuthKey).
func TestPreAuthKeyRotation(t *testing.T) {
	tests := []struct {
		name     string
		mutate   func(t *testing.T, c client.Client, f *instanceFakes)
		wantMint bool
	}{
		{name: "valid key kept", mutate: func(*testing.T, client.Client, *instanceFakes) {}},
		{
			name:   "used key kept (single-use by design; no new keys on reconcile)",
			mutate: func(_ *testing.T, _ client.Client, f *instanceFakes) { f.hs.MarkPreAuthKeysUsed(alphaNS) },
		},
		{
			// Spec "Idempotent reconcile": consumed keys are kept even once
			// past their expiry; only an expired unused key is replaced.
			name: "used key kept after it expires",
			mutate: func(_ *testing.T, _ client.Client, f *instanceFakes) {
				f.hs.MarkPreAuthKeysUsed(alphaNS)
				f.hs.ExpirePreAuthKeys(alphaNS)
			},
		},
		{
			name:     "expired key replaced",
			mutate:   func(_ *testing.T, _ client.Client, f *instanceFakes) { f.hs.ExpirePreAuthKeys(alphaNS) },
			wantMint: true,
		},
		{
			name:     "key unknown to the instance replaced",
			mutate:   func(_ *testing.T, _ client.Client, f *instanceFakes) { f.hs.DeletePreAuthKeys(alphaNS) },
			wantMint: true,
		},
		{
			name: "deleted Secret recreated",
			mutate: func(t *testing.T, c client.Client, _ *instanceFakes) {
				require.NoError(t, c.Delete(context.Background(), getSecret(t, c, PreAuthKeySecretName)))
			},
			wantMint: true,
		},
		{
			name: "Secret without key ID replaced",
			mutate: func(t *testing.T, c client.Client, _ *instanceFakes) {
				s := getSecret(t, c, PreAuthKeySecretName)
				delete(s.Annotations, AnnotationPreAuthKeyID)
				require.NoError(t, c.Update(context.Background(), s))
			},
			wantMint: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := newFakeClient(t, newTenant("alpha"))
			f := newInstanceFakes(t)
			r := newWiredReconciler(t, c, f)

			_, err := reconcileTenant(t, r, "alpha")
			require.NoError(t, err)

			before := string(getSecret(t, c, PreAuthKeySecretName).Data[PreAuthKeySecretKey])

			tt.mutate(t, c, f)

			_, err = reconcileTenant(t, r, "alpha")
			require.NoError(t, err)

			after := getSecret(t, c, PreAuthKeySecretName)
			wantCreates := 1
			if tt.wantMint {
				wantCreates = 2
				require.NotEqual(t, before, string(after.Data[PreAuthKeySecretKey]))
			} else {
				require.Equal(t, before, string(after.Data[PreAuthKeySecretKey]))
			}

			require.Equal(t, wantCreates, f.hs.Calls(alphaNS).CreatePreAuthKey)
			require.Equal(t, 1, f.hs.Calls(alphaNS).CreateUser, "the user is never recreated")
			requireCondition(t, getTenant(t, c, "alpha"), tenancyv1alpha1.ConditionReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
		})
	}
}

// Expiry uses the instance's expiration against the reconciler's clock.
func TestPreAuthKeyExpiryUsesClock(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	f := newInstanceFakes(t)
	r := newWiredReconciler(t, c, f)

	_, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	r.Clock = func() time.Time { return time.Now().Add(DefaultPreAuthKeyExpiration + time.Hour) }

	_, err = reconcileTenant(t, r, "alpha")
	require.NoError(t, err)
	require.Equal(t, 2, f.hs.Calls(alphaNS).CreatePreAuthKey)
}

// newFakeClientNoKubelet is a fake client where Deployments never become
// available on their own; HTTPRoutes are still accepted.
func newFakeClientNoKubelet(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()

	scheme, err := testenv.Scheme()
	require.NoError(t, err)

	return fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&tenancyv1alpha1.Tenant{}).
		WithObjects(append([]client.Object{adminSecretFixture()}, objs...)...).
		WithInterceptorFuncs(gatewayInterceptor()).
		Build()
}

// A tenant whose Deployment is not available is not Ready and nothing is
// exec'd; once it is available the bootstrap completes.
func TestInstanceWaitsForAvailability(t *testing.T) {
	c := newFakeClientNoKubelet(t, newTenant("alpha"))
	f := newInstanceFakes(t)
	r := newWiredReconciler(t, c, f)

	res, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)
	require.Equal(t, instanceProgressRequeue, res.RequeueAfter)

	tenant := getTenant(t, c, "alpha")
	requireCondition(t, tenant, tenancyv1alpha1.ConditionInstanceReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonInstanceProgressing)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonStageFailed)
	require.Empty(t, f.exec.Calls())
	require.True(t, secretAbsent(t, c, AdminKeySecretName))
	require.Empty(t, tenant.Status.PreAuthKeySecret)

	ctx := context.Background()
	d := &appsv1.Deployment{}
	require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: alphaNS, Name: workload.DeploymentName}, d))
	markDeploymentAvailable(d)
	require.NoError(t, c.Status().Update(ctx, d))

	pod := simulatedPod(d)
	markPodReady(pod)
	require.NoError(t, c.Create(ctx, pod))

	_, err = reconcileTenant(t, r, "alpha")
	require.NoError(t, err)
	requireCondition(t, getTenant(t, c, "alpha"), tenancyv1alpha1.ConditionReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
}

// Spec "Unsafe server URL refused": the renderer's error stops the tenant
// short of Ready.
func TestUnsafeConfigIsRefused(t *testing.T) {
	r := &TenantReconciler{}
	status := &tenancyv1alpha1.TenantStatus{IPv4Prefix: "100.64.4.0/22", IPv6Prefix: "fd7a:115c:a1e0:2::/64"}

	ids := naming.Derive("alpha")
	ids.MagicDNSBaseDomain = "know-me.tools" // server_url would be under base_domain

	_, err := r.renderTenantConfig("alpha", ids, status)
	require.ErrorIs(t, err, hsconfig.ErrServerURLSuffix)

	ids.MagicDNSBaseDomain = ids.Hostname
	_, err = r.renderTenantConfig("alpha", ids, status)
	require.ErrorIs(t, err, hsconfig.ErrServerURLSame)
}

// Invalid instance settings stop at InstanceReady with ConfigInvalid.
func TestInstanceConfigInvalid(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	f := newInstanceFakes(t)
	r := newWiredReconciler(t, c, f)
	r.Instance.Image = "localhost/headscale-dev:latest"

	res, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)
	require.Equal(t, permanentFailureRequeue, res.RequeueAfter)

	tenant := getTenant(t, c, "alpha")
	requireCondition(t, tenant, tenancyv1alpha1.ConditionInstanceReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonConfigInvalid)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonStageFailed)

	err = c.Get(context.Background(), types.NamespacedName{Namespace: alphaNS, Name: workload.DeploymentName}, &appsv1.Deployment{})
	require.True(t, apierrors.IsNotFound(err), "nothing is deployed with an unpinned image")
}

// A config change updates the ConfigMap and rolls the pod; the PVC stays.
func TestConfigChangeRollsDeployment(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	f := newInstanceFakes(t)
	r := newWiredReconciler(t, c, f)

	_, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	ctx := context.Background()
	key := types.NamespacedName{Namespace: alphaNS, Name: workload.DeploymentName}
	d := &appsv1.Deployment{}
	require.NoError(t, c.Get(ctx, key, d))
	hashBefore := d.Spec.Template.Annotations[workload.AnnotationConfigHash]

	r.Instance.LogLevel = "debug"

	_, err = reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	require.NoError(t, c.Get(ctx, key, d))
	require.NotEqual(t, hashBefore, d.Spec.Template.Annotations[workload.AnnotationConfigHash])

	cm := &corev1.ConfigMap{}
	require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: alphaNS, Name: workload.ConfigMapName}, cm))
	require.Contains(t, cm.Data[hsconfig.ConfigFileName], "level: debug")
}

// A weakened allow policy is restored (e.g. one admitting another tenant).
func TestAllowPolicyDriftIsRestored(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	r := newReconciler(t, c)

	_, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	ctx := context.Background()
	key := types.NamespacedName{Namespace: alphaNS, Name: workload.PolicyAllowHTTP}
	np := &networkingv1.NetworkPolicy{}
	require.NoError(t, c.Get(ctx, key, np))

	np.Spec.Ingress = append(np.Spec.Ingress, networkingv1.NetworkPolicyIngressRule{
		From: []networkingv1.NetworkPolicyPeer{{NamespaceSelector: &metav1.LabelSelector{
			MatchLabels: map[string]string{"kubernetes.io/metadata.name": "tenant-bravo"},
		}}},
	})
	require.NoError(t, c.Update(ctx, np))

	_, err = reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	require.NoError(t, c.Get(ctx, key, np))
	require.Len(t, np.Spec.Ingress, 2, "the extra rule must be removed")
}
