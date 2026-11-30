package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/go-logr/logr/funcr"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/pgprovision"
)

// fakeAdminSecretKey is where the fake-client tests keep the admin Secret.
var fakeAdminSecretKey = types.NamespacedName{Namespace: "controlplane-system", Name: "postgres-admin"}

const fakeAdminPassword = "fake-admin-password-0123456789"

func adminSecretFixture() *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: fakeAdminSecretKey.Namespace, Name: fakeAdminSecretKey.Name},
		Data: map[string][]byte{
			pgprovision.AdminKeyHost:     []byte("postgres.controlplane-postgres.svc.cluster.local"),
			pgprovision.AdminKeyPort:     []byte("5432"),
			pgprovision.AdminKeyUser:     []byte("postgres"),
			pgprovision.AdminKeyPassword: []byte(fakeAdminPassword),
			pgprovision.AdminKeySSLMode:  []byte("disable"),
		},
	}
}

// fakeProvisioner records Ensure calls and fails with err when set. It also
// enforces the real provisioner's input contract, so a reconciler bug that
// passed a bad identifier or password would surface here.
type fakeProvisioner struct {
	mu     sync.Mutex
	err    error
	calls  []provisionCall
	admins []pgprovision.AdminConfig
	limits []int

	// Drop: dropErr fails every Drop; dropResult is returned on success.
	dropErr    error
	dropResult pgprovision.DropResult
	drops      []provisionCall
}

type provisionCall struct {
	name     string
	password string
	ownerUID string
}

func (f *fakeProvisioner) factory(admin pgprovision.AdminConfig, connectionLimit int) DatabaseProvisioner {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.admins = append(f.admins, admin)
	f.limits = append(f.limits, connectionLimit)

	return f
}

func (f *fakeProvisioner) Ensure(_ context.Context, name, password, ownerUID string) error {
	if err := pgprovision.ValidateIdentifier(name); err != nil {
		return err
	}

	if err := pgprovision.ValidatePassword(password); err != nil {
		return err
	}

	if err := pgprovision.ValidateOwnerUID(ownerUID); err != nil {
		return err
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	f.calls = append(f.calls, provisionCall{name: name, password: password, ownerUID: ownerUID})

	return f.err
}

// Drop records the call and returns dropResult or dropErr. It enforces the
// real provisioner's input contract like Ensure.
func (f *fakeProvisioner) Drop(_ context.Context, name, ownerUID string) (pgprovision.DropResult, error) {
	if err := pgprovision.ValidateIdentifier(name); err != nil {
		return pgprovision.DropResult{}, err
	}

	if err := pgprovision.ValidateOwnerUID(ownerUID); err != nil {
		return pgprovision.DropResult{}, err
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	f.drops = append(f.drops, provisionCall{name: name, ownerUID: ownerUID})

	// Like the real Drop, a failing call still reports what it did before
	// the error (dropped objects, databases it reopened).
	return f.dropResult, f.dropErr
}

func (f *fakeProvisioner) setDrop(result pgprovision.DropResult, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.dropResult = result
	f.dropErr = err
}

func (f *fakeProvisioner) Drops() []provisionCall {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]provisionCall(nil), f.drops...)
}

func (f *fakeProvisioner) setErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.err = err
}

func (f *fakeProvisioner) Calls() []provisionCall {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]provisionCall(nil), f.calls...)
}

func newDatabaseReconciler(t *testing.T, c client.Client, fp *fakeProvisioner) *TenantReconciler {
	t.Helper()

	r := newReconciler(t, c)
	r.NewProvisioner = fp.factory

	return r
}

func getDatabaseSecret(t *testing.T, c client.Client, namespace string) *corev1.Secret {
	t.Helper()

	s := &corev1.Secret{}
	require.NoError(t, c.Get(context.Background(), types.NamespacedName{Namespace: namespace, Name: DatabaseSecretName}, s))

	return s
}

// requireStatusHasNoPassword fails if the tenant's status (as the API would serve
// it) contains password.
func requireStatusHasNoPassword(t *testing.T, tenant *tenancyv1alpha1.Tenant, password string) {
	t.Helper()

	raw, err := json.Marshal(tenant.Status)
	require.NoError(t, err)
	require.NotContains(t, string(raw), password, "status must not contain the database password")
}

// Spec "Per-tenant role and database / First reconcile" and "Tenant
// database credential Secret": hs_team_a is provisioned with a generated
// password that is stored only in tenant-team-a/headscale-db.
func TestDatabaseFirstReconcileWritesSecret(t *testing.T) {
	c := newFakeClient(t, newTenant("team-a"), newTenant("other"))
	fp := &fakeProvisioner{}
	r := newDatabaseReconciler(t, c, fp)

	for _, name := range []string{"team-a", "other"} {
		_, err := reconcileTenant(t, r, name)
		require.NoError(t, err)
	}

	tenant := getTenant(t, c, "team-a")
	requireCondition(t, tenant, tenancyv1alpha1.ConditionDatabaseReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)

	calls := fp.Calls()
	require.Len(t, calls, 2)
	require.Equal(t, "hs_team_a", calls[0].name)
	require.Equal(t, "postgres.controlplane-postgres.svc.cluster.local", fp.admins[0].Host)
	require.Equal(t, fakeAdminPassword, string(fp.admins[0].Password))

	secret := getDatabaseSecret(t, c, "tenant-team-a")
	require.Equal(t, map[string][]byte{
		DatabaseKeyType: []byte("postgres"),
		DatabaseKeyHost: []byte("postgres.controlplane-postgres.svc.cluster.local"),
		DatabaseKeyPort: []byte("5432"),
		DatabaseKeyName: []byte("hs_team_a"),
		DatabaseKeyUser: []byte("hs_team_a"),
		DatabaseKeyPass: []byte(calls[0].password),
		DatabaseKeySSL:  []byte("disable"),
	}, secret.Data)
	require.Equal(t, "team-a", secret.Labels[tenancyv1alpha1.LabelTenant])
	require.Equal(t, tenancyv1alpha1.ManagedByValue, secret.Labels[tenancyv1alpha1.LabelManagedBy])
	require.Empty(t, secret.OwnerReferences, "tenant resources must not be garbage-collectable")
	require.GreaterOrEqual(t, len(calls[0].password), pgprovision.MinPasswordLength)
	require.NotEqual(t, calls[0].password, calls[1].password, "tenants must not share a password")

	// The password lives only in team-a's namespace.
	all := &corev1.SecretList{}
	require.NoError(t, c.List(context.Background(), all))

	for i := range all.Items {
		s := &all.Items[i]
		if s.Namespace == "tenant-team-a" && s.Name == DatabaseSecretName {
			continue
		}

		for k, v := range s.Data {
			require.NotEqual(t, calls[0].password, string(v), "copy of team-a's password in %s/%s key %s", s.Namespace, s.Name, k)
		}
	}

	requireStatusHasNoPassword(t, tenant, calls[0].password)
}

// Spec "Per-tenant role and database / Repeated reconcile": a second
// reconcile and an operator restart reuse and re-assert the stored password
// and do not rewrite the Secret.
func TestDatabaseRepeatedReconcileKeepsPassword(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	fp := &fakeProvisioner{}

	_, err := reconcileTenant(t, newDatabaseReconciler(t, c, fp), "alpha")
	require.NoError(t, err)

	before := getDatabaseSecret(t, c, "tenant-alpha")

	_, err = reconcileTenant(t, newDatabaseReconciler(t, c, fp), "alpha")
	require.NoError(t, err)
	_, err = reconcileTenant(t, newDatabaseReconciler(t, c, fp), "alpha") // restart
	require.NoError(t, err)

	calls := fp.Calls()
	require.Len(t, calls, 3)

	for _, call := range calls {
		require.Equal(t, calls[0].password, call.password, "the stored password must be re-asserted, not replaced")
	}

	after := getDatabaseSecret(t, c, "tenant-alpha")
	require.Equal(t, before.ResourceVersion, after.ResourceVersion, "converged Secret must not be rewritten")
}

// Design decision 3: a lost Secret yields a new password, set on the role
// before the Secret is written again.
func TestDatabaseLostSecretGetsNewPassword(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	fp := &fakeProvisioner{}
	r := newDatabaseReconciler(t, c, fp)

	_, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)
	require.NoError(t, c.Delete(context.Background(), getDatabaseSecret(t, c, "tenant-alpha")))

	_, err = reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	calls := fp.Calls()
	require.Len(t, calls, 2)
	require.NotEqual(t, calls[0].password, calls[1].password)
	require.Equal(t, calls[1].password, string(getDatabaseSecret(t, c, "tenant-alpha").Data[DatabaseKeyPass]))
}

// A Secret whose password was tampered with (too short) is repaired with a
// fresh password; foreign labels on it are kept.
func TestDatabaseUnusablePasswordIsReplaced(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	fp := &fakeProvisioner{}
	r := newDatabaseReconciler(t, c, fp)

	_, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	secret := getDatabaseSecret(t, c, "tenant-alpha")
	secret.Data[DatabaseKeyPass] = []byte("weak")
	secret.Labels["team"] = "ops"
	require.NoError(t, c.Update(context.Background(), secret))

	_, err = reconcileTenant(t, r, "alpha")
	require.NoError(t, err)

	calls := fp.Calls()
	require.Len(t, calls, 2)
	require.NoError(t, pgprovision.ValidatePassword(calls[1].password))

	after := getDatabaseSecret(t, c, "tenant-alpha")
	require.Equal(t, calls[1].password, string(after.Data[DatabaseKeyPass]))
	require.Equal(t, "ops", after.Labels["team"])
}

// Spec "Admin credentials by reference / Missing admin Secret".
func TestDatabaseMissingAdminSecret(t *testing.T) {
	c := newFakeClientWithoutAdminSecret(t, newTenant("alpha"))
	fp := &fakeProvisioner{}
	r := newDatabaseReconciler(t, c, fp)

	res, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err, "a missing admin Secret is a condition, not an error")
	require.Positive(t, res.RequeueAfter)

	tenant := getTenant(t, c, "alpha")
	requireCondition(t, tenant, tenancyv1alpha1.ConditionDatabaseReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonAdminSecretMissing)
	require.Contains(t, meta.FindStatusCondition(tenant.Status.Conditions, tenancyv1alpha1.ConditionDatabaseReady).Message,
		fakeAdminSecretKey.String(), "the reason must name the missing Secret reference")
	requireCondition(t, tenant, tenancyv1alpha1.ConditionReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonStageFailed)

	require.Empty(t, fp.Calls(), "no database may be created without admin credentials")

	err = c.Get(context.Background(), types.NamespacedName{Namespace: "tenant-alpha", Name: DatabaseSecretName}, &corev1.Secret{})
	require.True(t, apierrors.IsNotFound(err))

	// Once the Secret appears, the next reconcile provisions.
	require.NoError(t, c.Create(context.Background(), adminSecretFixture()))

	_, err = reconcileTenant(t, r, "alpha")
	require.NoError(t, err)
	requireCondition(t, getTenant(t, c, "alpha"), tenancyv1alpha1.ConditionDatabaseReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
}

func TestDatabaseAdminSecretNotConfigured(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	fp := &fakeProvisioner{}
	r := newDatabaseReconciler(t, c, fp)
	r.AdminSecret = types.NamespacedName{}

	_, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)
	requireCondition(t, getTenant(t, c, "alpha"), tenancyv1alpha1.ConditionDatabaseReady, metav1.ConditionFalse,
		tenancyv1alpha1.ReasonAdminSecretNotConfigured)
	require.Empty(t, fp.Calls())
}

func TestDatabaseInvalidAdminSecret(t *testing.T) {
	broken := adminSecretFixture()
	delete(broken.Data, pgprovision.AdminKeyHost)

	c := newFakeClientWithoutAdminSecret(t, newTenant("alpha"), broken)
	fp := &fakeProvisioner{}
	r := newDatabaseReconciler(t, c, fp)

	res, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)
	require.Positive(t, res.RequeueAfter)

	tenant := getTenant(t, c, "alpha")
	requireCondition(t, tenant, tenancyv1alpha1.ConditionDatabaseReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonAdminSecretInvalid)

	msg := meta.FindStatusCondition(tenant.Status.Conditions, tenancyv1alpha1.ConditionDatabaseReady).Message
	require.Contains(t, msg, "host")
	require.NotContains(t, msg, fakeAdminPassword)
	require.Empty(t, fp.Calls())
}

// Spec "Database readiness / Postgres unavailable": DatabaseReady is False,
// the Tenant is not Ready, the error is returned so controller-runtime
// retries with backoff, and no Secret is written for an unset password.
func TestDatabasePostgresUnavailable(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	fp := &fakeProvisioner{err: errors.New("connect to postgres: dial tcp 10.0.0.5:5432: connect: connection refused")}
	r := newDatabaseReconciler(t, c, fp)

	_, err := reconcileTenant(t, r, "alpha")
	require.Error(t, err, "the error must be returned so the request is retried with backoff")

	calls := fp.Calls()
	require.Len(t, calls, 1)
	require.NotContains(t, err.Error(), calls[0].password)

	tenant := getTenant(t, c, "alpha")
	requireCondition(t, tenant, tenancyv1alpha1.ConditionDatabaseReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonDatabaseUnavailable)
	requireCondition(t, tenant, tenancyv1alpha1.ConditionReady, metav1.ConditionFalse, tenancyv1alpha1.ReasonStageFailed)
	requireStatusHasNoPassword(t, tenant, calls[0].password)

	err = c.Get(context.Background(), types.NamespacedName{Namespace: "tenant-alpha", Name: DatabaseSecretName}, &corev1.Secret{})
	require.True(t, apierrors.IsNotFound(err), "the Secret is written only after the role accepted the password")

	// Recovery: Postgres comes back.
	fp.mu.Lock()
	fp.err = nil
	fp.mu.Unlock()

	_, err = reconcileTenant(t, r, "alpha")
	require.NoError(t, err)
	requireCondition(t, getTenant(t, c, "alpha"), tenancyv1alpha1.ConditionReady, metav1.ConditionTrue, tenancyv1alpha1.ReasonSucceeded)
}

func TestDatabaseRefusedInputIsPermanent(t *testing.T) {
	c := newFakeClient(t, newTenant("alpha"))
	fp := &fakeProvisioner{err: fmt.Errorf("wrapped: %w", pgprovision.ErrInvalidIdentifier)}
	r := newDatabaseReconciler(t, c, fp)

	res, err := reconcileTenant(t, r, "alpha")
	require.NoError(t, err)
	require.Equal(t, permanentFailureRequeue, res.RequeueAfter)
	requireCondition(t, getTenant(t, c, "alpha"), tenancyv1alpha1.ConditionDatabaseReady, metav1.ConditionFalse,
		tenancyv1alpha1.ReasonDatabaseRefused)
}

// Spec "Secret written to tenant namespace only": operator logs contain no
// password, at any verbosity, on success and on failure.
func TestDatabasePasswordNeverLogged(t *testing.T) {
	var logs bytes.Buffer

	logger := funcr.New(func(prefix, args string) {
		logs.WriteString(prefix + " " + args + "\n")
	}, funcr.Options{Verbosity: 10})
	ctx := logf.IntoContext(context.Background(), logger)

	c := newFakeClient(t, newTenant("alpha"), newTenant("bravo"))
	fp := &fakeProvisioner{}
	r := newDatabaseReconciler(t, c, fp)

	_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: "alpha"}})
	require.NoError(t, err)

	fp.mu.Lock()
	fp.err = errors.New("connection refused")
	fp.mu.Unlock()

	_, err = r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: "bravo"}})
	require.Error(t, err)

	require.Contains(t, logs.String(), "tenant database", "the logger must have been used for this check to mean anything")

	for _, call := range fp.Calls() {
		require.NotContains(t, logs.String(), call.password)
	}

	require.NotContains(t, logs.String(), fakeAdminPassword)
	require.False(t, strings.Contains(logs.String(), DatabaseKeyPass+"="), "Secret data must not be logged")
}

// The Secret keys are the environment variables headscale's viper config
// reads (prefix HEADSCALE_, "." -> "_"); provision-tenant-headscale-instance
// relies on this to consume the Secret with envFrom.
func TestDatabaseSecretKeysMatchHeadscaleEnv(t *testing.T) {
	viperKeys := map[string]string{
		DatabaseKeyType: "database.type",
		DatabaseKeyHost: "database.postgres.host",
		DatabaseKeyPort: "database.postgres.port",
		DatabaseKeyName: "database.postgres.name",
		DatabaseKeyUser: "database.postgres.user",
		DatabaseKeyPass: "database.postgres.pass",
		DatabaseKeySSL:  "database.postgres.ssl",
	}

	for envKey, viperKey := range viperKeys {
		require.Equal(t, "HEADSCALE_"+strings.ToUpper(strings.ReplaceAll(viperKey, ".", "_")), envKey)
	}

	secret := DatabaseSecret("tenant-alpha", newTenant("alpha"), pgprovision.AdminConfig{Host: "h", Port: 1, SSLMode: "require"}, "hs_alpha", "pw")
	require.Len(t, secret.Data, len(viperKeys), "every Secret key must map to a headscale setting")
}
