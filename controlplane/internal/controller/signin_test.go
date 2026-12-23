package controller

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/signin"
	"github.com/juanfont/headscale/controlplane/internal/workload"
)

// These tests cover tenant-instance "Sign-in with an account".

const (
	defaultIssuer   = "https://oauth.example.com"
	otherIssuer     = "https://other.example.com"
	signInSecretVal = "s3cr3t-client-value"
)

// fakeSignIn answers per issuer; an issuer without an entry works.
type fakeSignIn struct{ errs map[string]error }

func (f *fakeSignIn) Check(_ context.Context, issuer string) error { return f.errs[issuer] }

type signInFixture struct {
	c     client.Client
	r     *TenantReconciler
	fakes *instanceFakes
	check *fakeSignIn
	now   time.Time
}

func newSignInFixture(t *testing.T) *signInFixture {
	t.Helper()

	tenant := newTenant("alpha")
	tenant.Spec.SignIn = &tenancyv1alpha1.SignInSpec{ClientID: "alpha", AllowedEmails: []string{"sam@example.com"}}

	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: workload.SignInSecretName, Namespace: alphaNS},
		Data:       map[string][]byte{"client_secret": []byte(signInSecretVal), "next": []byte("another-value")},
	}

	f := &signInFixture{c: newFakeClient(t, tenant, secret), check: &fakeSignIn{errs: map[string]error{}}, now: time.Now()}
	f.r = newBareReconciler(t, f.c)
	f.fakes = newInstanceFakes(t)
	f.fakes.wire(f.r)
	f.fakes.hs.SetSignInLoaded(alphaNS, true)
	f.r.Instance.DefaultSignInIssuer = defaultIssuer
	f.r.SignIn = f.check
	f.r.Clock = func() time.Time { return f.now }

	return f
}

// reconcile requires Ready=True: no sign-in problem may change it.
func (f *signInFixture) reconcile(t *testing.T) *tenancyv1alpha1.Tenant {
	t.Helper()

	return reconcileReady(t, f.r, f.c, "alpha")
}

func (f *signInFixture) update(t *testing.T, change func(*tenancyv1alpha1.Tenant)) {
	t.Helper()

	tenant := getTenant(t, f.c, "alpha")
	change(tenant)
	require.NoError(t, f.c.Update(context.Background(), tenant))
}

func (f *signInFixture) config(t *testing.T) string {
	t.Helper()

	cm := &corev1.ConfigMap{}
	require.NoError(t, f.c.Get(context.Background(), client.ObjectKey{Namespace: alphaNS, Name: workload.ConfigMapName}, cm))

	return cm.Data["config.yaml"]
}

func (f *signInFixture) template(t *testing.T) corev1.PodTemplateSpec {
	t.Helper()

	d := &appsv1.Deployment{}
	require.NoError(t, f.c.Get(context.Background(), client.ObjectKey{Namespace: alphaNS, Name: workload.DeploymentName}, d))

	return d.Spec.Template
}

// mountedSecret is the value the pod reads.
func (f *signInFixture) mountedSecret(t *testing.T) string {
	t.Helper()

	secret := &corev1.Secret{}
	require.NoError(t, f.c.Get(context.Background(), client.ObjectKey{Namespace: alphaNS, Name: workload.SignInActiveSecretName}, secret))

	return string(secret.Data["client_secret"])
}

func (f *signInFixture) setSecret(t *testing.T, key, value string) {
	t.Helper()

	secret := &corev1.Secret{}
	require.NoError(t, f.c.Get(context.Background(), client.ObjectKey{Namespace: alphaNS, Name: workload.SignInSecretName}, secret))
	secret.Data[key] = []byte(value)
	require.NoError(t, f.c.Update(context.Background(), secret))
}

func (f *signInFixture) egressRules(t *testing.T) int {
	t.Helper()

	p := &networkingv1.NetworkPolicy{}
	require.NoError(t, f.c.Get(context.Background(), client.ObjectKey{Namespace: alphaNS, Name: workload.PolicyAllowEgress}, p))

	return len(p.Spec.Egress)
}

func TestSignInWithDefaultService(t *testing.T) {
	f := newSignInFixture(t)
	tenant := f.reconcile(t)

	requireCondition(t, tenant, tenancyv1alpha1.ConditionSignInReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
	require.Equal(t, defaultIssuer, tenant.Status.SignIn.Issuer)

	cfg := f.config(t)
	require.Contains(t, cfg, "issuer: "+defaultIssuer)
	require.Contains(t, cfg, "- sam@example.com")
	require.Equal(t, 3, f.egressRules(t))
	require.NotContains(t, cfg, signInSecretVal, "the ConfigMap must not hold the secret")
	requireNoSecretValues(t, tenant, fmt.Sprint(f.template(t)), signInSecretVal)
}

func TestSignInIsPolled(t *testing.T) {
	f := newSignInFixture(t)

	res, err := reconcileTenant(t, f.r, "alpha")
	require.NoError(t, err)
	require.Equal(t, signInRecheck, res.RequeueAfter)

	f.check.errs[defaultIssuer] = signin.ErrUnavailable
	res, err = reconcileTenant(t, f.r, "alpha")
	require.NoError(t, err)
	require.Equal(t, signInRetry, res.RequeueAfter)
}

// Unchanged results must not write status, or every write would trigger
// the next reconcile.
func TestSignInStatusSettles(t *testing.T) {
	f := newSignInFixture(t)

	for _, checkErr := range []error{nil, signin.ErrUnavailable} {
		f.check.errs[defaultIssuer] = checkErr
		before := f.reconcile(t).ResourceVersion
		require.Equal(t, before, f.reconcile(t).ResourceVersion)
	}
}

func TestSignInOffRemovesEverything(t *testing.T) {
	f := newSignInFixture(t)
	f.reconcile(t)
	f.update(t, func(tn *tenancyv1alpha1.Tenant) { tn.Spec.SignIn = nil })
	tenant := f.reconcile(t)

	require.Nil(t, tenant.Status.SignIn)
	require.Nil(t, meta.FindStatusCondition(tenant.Status.Conditions, tenancyv1alpha1.ConditionSignInReady))
	require.NotContains(t, f.config(t), "oidc:")
	require.Equal(t, 2, f.egressRules(t))
	require.Empty(t, f.mountedSecret(t), "the unused copy is emptied")
}

// Rule 2: a new service that fails its check leaves the previous one.
func TestSignInKeepsPreviousServiceUntilNewOnePasses(t *testing.T) {
	f := newSignInFixture(t)
	f.reconcile(t)

	f.check.errs[otherIssuer] = signin.ErrUnusable
	f.update(t, func(tn *tenancyv1alpha1.Tenant) {
		tn.Spec.SignIn.Issuer = otherIssuer
		tn.Spec.SignIn.ClientSecretKey = "next"
	})
	tenant := f.reconcile(t)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionSignInReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonSignInServiceRefused)
	require.Equal(t, defaultIssuer, tenant.Status.SignIn.Issuer)
	require.Contains(t, f.config(t), "issuer: "+defaultIssuer)

	delete(f.check.errs, otherIssuer)
	tenant = f.reconcile(t)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionSignInReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
	require.Contains(t, f.config(t), "issuer: "+otherIssuer)

	require.Equal(t, "another-value", f.mountedSecret(t))
}

// The same edit may move to another service and remove a person: the person
// goes at once, and nobody new gets in through the previous service.
func TestSignInRemovalAppliesWhilePreviousServiceStays(t *testing.T) {
	f := newSignInFixture(t)
	f.update(t, func(tn *tenancyv1alpha1.Tenant) {
		tn.Spec.SignIn.AllowedEmails = []string{"eve@example.com", "sam@example.com"}
	})
	f.reconcile(t)

	f.check.errs[otherIssuer] = signin.ErrUnavailable
	f.update(t, func(tn *tenancyv1alpha1.Tenant) {
		tn.Spec.SignIn.Issuer = otherIssuer
		tn.Spec.SignIn.AllowedEmails = []string{"kim@example.com", "sam@example.com"}
	})
	tenant := f.reconcile(t)
	require.Equal(t, defaultIssuer, tenant.Status.SignIn.Issuer)
	require.Equal(t, []string{"sam@example.com"}, tenant.Status.SignIn.AllowedEmails)
	require.NotContains(t, f.config(t), "eve@example.com")

	// Nobody left: off, because an empty list admits everyone.
	f.update(t, func(tn *tenancyv1alpha1.Tenant) { tn.Spec.SignIn.AllowedEmails = []string{"kim@example.com"} })
	require.Nil(t, f.reconcile(t).Status.SignIn)
	require.NotContains(t, f.config(t), "oidc:")
}

// A tenant whose earlier stage fails must not keep saying sign-in works.
func TestSignInUnknownWhenEarlierStageFails(t *testing.T) {
	f := newSignInFixture(t)
	f.reconcile(t)

	f.r.AdminSecret.Name = "missing"
	_, _ = reconcileTenant(t, f.r, "alpha")
	requireCondition(t, getTenant(t, f.c, "alpha"), tenancyv1alpha1.ConditionSignInReady, metav1.ConditionUnknown, tenancyv1alpha1.ReasonPending)
}

// Removing a person must not wait for a service that is down.
func TestSignInListChangeAppliesDuringOutage(t *testing.T) {
	f := newSignInFixture(t)
	f.reconcile(t)

	f.check.errs[defaultIssuer] = signin.ErrUnavailable
	f.update(t, func(tn *tenancyv1alpha1.Tenant) { tn.Spec.SignIn.AllowedEmails = []string{"kim@example.com"} })
	tenant := f.reconcile(t)

	requireCondition(t, tenant, tenancyv1alpha1.ConditionSignInReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonSignInServiceUnavailable)
	require.NotContains(t, f.config(t), "sam@example.com")
	require.Contains(t, f.config(t), "kim@example.com")
}

// Deleting the secret turns sign-in off. Until the operator notices, the pod
// can still start, because it mounts the operator's copy.
func TestSignInWithoutSecret(t *testing.T) {
	f := newSignInFixture(t)
	f.reconcile(t)

	volumes := f.template(t).Spec.Volumes
	require.Equal(t, workload.SignInActiveSecretName, volumes[len(volumes)-1].Secret.SecretName)

	require.NoError(t, f.c.Delete(context.Background(),
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: workload.SignInSecretName, Namespace: alphaNS}}))
	tenant := f.reconcile(t)

	requireCondition(t, tenant, tenancyv1alpha1.ConditionSignInReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonSignInSecretMissing)
	require.NotContains(t, f.config(t), "oidc:")

	for _, v := range f.template(t).Spec.Volumes {
		require.Nil(t, v.Secret, "no secret is mounted while sign-in is off")
	}
}

// headscale trims the secret and does not start on an empty one.
func TestSignInWithBlankSecret(t *testing.T) {
	f := newSignInFixture(t)
	f.setSecret(t, "client_secret", " \n")

	requireCondition(t, f.reconcile(t), tenancyv1alpha1.ConditionSignInReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonSignInSecretMissing)
	require.NotContains(t, f.config(t), "oidc:")
}

func TestSignInWithoutAnyIssuer(t *testing.T) {
	f := newSignInFixture(t)
	f.r.Instance.DefaultSignInIssuer = ""

	requireCondition(t, f.reconcile(t), tenancyv1alpha1.ConditionSignInReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonSignInNotConfigured)
}

func TestSignInSecretRotationRollsPod(t *testing.T) {
	f := newSignInFixture(t)
	f.reconcile(t)
	before := f.template(t).Annotations[workload.AnnotationSignInSecretVersion]
	require.NotEmpty(t, before)

	// Preparing the next service's secret restarts nothing.
	f.setSecret(t, "later", "prepared")
	f.reconcile(t)
	require.Equal(t, before, f.template(t).Annotations[workload.AnnotationSignInSecretVersion])

	f.setSecret(t, "client_secret", "rotated")
	f.reconcile(t)
	require.Equal(t, "rotated", f.mountedSecret(t))

	require.NotEqual(t, before, f.template(t).Annotations[workload.AnnotationSignInSecretVersion])
}

// Rule 5: an instance that started during an outage is restarted once the
// service answers, never while it is down, and not in a tight loop.
func TestSignInRecoversAfterOutage(t *testing.T) {
	f := newSignInFixture(t)
	f.reconcile(t)

	restartedAt := func() string { return f.template(t).Annotations[workload.AnnotationSignInRestartedAt] }

	f.fakes.hs.SetSignInLoaded(alphaNS, false)
	f.check.errs[defaultIssuer] = signin.ErrUnavailable
	f.reconcile(t)
	f.reconcile(t)
	require.Empty(t, restartedAt(), "a restart during the outage would not help")

	delete(f.check.errs, defaultIssuer)

	tenant := f.reconcile(t) // decides to restart.
	requireCondition(t, tenant, tenancyv1alpha1.ConditionSignInReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonSignInStarting)
	f.reconcile(t) // rolls the pod.

	first := restartedAt()
	require.NotEmpty(t, first)

	f.reconcile(t)
	f.reconcile(t)
	require.Equal(t, first, restartedAt(), "no second restart within the interval")

	f.now = f.now.Add(signInRestartInterval + time.Second)
	f.reconcile(t)
	f.reconcile(t)
	require.NotEqual(t, first, restartedAt())

	f.fakes.hs.SetSignInLoaded(alphaNS, true)
	tenant = f.reconcile(t)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionSignInReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
	require.Zero(t, tenant.Status.SignIn.Restarts)
}

func TestSignInRestartDelay(t *testing.T) {
	require.Equal(t, signInRestartInterval, signInRestartDelay(1))
	require.Equal(t, 2*signInRestartInterval, signInRestartDelay(2))
	require.Equal(t, signInRestartMaxInterval, signInRestartDelay(1000))
}

// Rule 1, on the shipped CRD: an empty list, which headscale reads as
// everyone, and both lists, which it reads as a match in both, are refused.
func TestAdmissionSignIn(t *testing.T) {
	s := requireEnvSuite(t)

	emails, domains := []string{"sam@example.com"}, []string{"example.com"}
	tests := []struct {
		name string
		spec tenancyv1alpha1.SignInSpec
		want string
	}{
		{"nobody", tenancyv1alpha1.SignInSpec{ClientID: "x"}, "everyone with an account could join"},
		{"both", tenancyv1alpha1.SignInSpec{ClientID: "x", AllowedEmails: emails, AllowedDomains: domains}, "not both"},
		{"no client", tenancyv1alpha1.SignInSpec{AllowedEmails: emails}, "clientID"},
		{"http", tenancyv1alpha1.SignInSpec{Issuer: "http://a.example", ClientID: "x", AllowedEmails: emails}, "issuer"},
		{"password", tenancyv1alpha1.SignInSpec{Issuer: "https://u:p@a.example", ClientID: "x", AllowedEmails: emails}, "issuer"},
		{"not an email", tenancyv1alpha1.SignInSpec{ClientID: "x", AllowedEmails: []string{"sam"}}, "allowedEmails"},
		{"not a domain", tenancyv1alpha1.SignInSpec{ClientID: "x", AllowedDomains: []string{"@example.com"}}, "allowedDomains"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tenant := newTenant("signin-refused")
			tenant.Spec.SignIn = &tt.spec
			err := s.client.Create(context.Background(), tenant, client.DryRunAll)
			require.True(t, apierrors.IsInvalid(err), "want Invalid, got %v", err)
			require.ErrorContains(t, err, tt.want)
		})
	}

	for _, spec := range []tenancyv1alpha1.SignInSpec{{ClientID: "x", AllowedEmails: emails}, {Issuer: "https://a.example/", ClientID: "x", AllowedDomains: domains}} {
		tenant := newTenant("signin-ok")
		tenant.Spec.SignIn = &spec
		require.NoError(t, s.client.Create(context.Background(), tenant, client.DryRunAll))
	}
}
