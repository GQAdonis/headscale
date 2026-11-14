package controller

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	tenancyv1alpha1 "github.com/juanfont/headscale/controlplane/api/v1alpha1"
	"github.com/juanfont/headscale/controlplane/internal/naming"
	"github.com/juanfont/headscale/controlplane/internal/pgprovision"
)

// DatabaseSecretName is the per-tenant Secret, in tenant-<name>, holding
// the tenant's Postgres connection settings and password.
const DatabaseSecretName = "headscale-db" //nolint:gosec // G101: a Secret name, not a credential.

// Keys of the headscale-db Secret. They are exactly the environment
// variables headscale's viper configuration reads for database.type and
// database.postgres.{host,port,name,user,pass,ssl} (prefix HEADSCALE_,
// "." replaced by "_"; see hscontrol/types/config.go, not imported here).
// The tenant Deployment (provision-tenant-headscale-instance) can therefore
// consume the Secret with envFrom, and the password never enters the
// rendered config file.
//
//nolint:gosec // G101: environment variable names, not credentials.
const (
	DatabaseKeyType = "HEADSCALE_DATABASE_TYPE"
	DatabaseKeyHost = "HEADSCALE_DATABASE_POSTGRES_HOST"
	DatabaseKeyPort = "HEADSCALE_DATABASE_POSTGRES_PORT"
	DatabaseKeyName = "HEADSCALE_DATABASE_POSTGRES_NAME"
	DatabaseKeyUser = "HEADSCALE_DATABASE_POSTGRES_USER"
	DatabaseKeyPass = "HEADSCALE_DATABASE_POSTGRES_PASS"
	// DatabaseKeySSL carries the admin Secret's sslmode. headscale maps
	// "true"/"false" specially and passes any other value through as
	// sslmode, so libpq values such as "disable" or "require" work as is.
	DatabaseKeySSL = "HEADSCALE_DATABASE_POSTGRES_SSL"
)

// databaseTypePostgres is headscale's database.type value for Postgres.
const databaseTypePostgres = "postgres"

// adminSecretRequeue is how often a Tenant waiting for the admin Secret is
// retried. The admin Secret is not watched (watching Secrets would need
// cluster-wide list/watch), so this poll is what picks it up.
const adminSecretRequeue = 30 * time.Second

// DatabaseProvisioner ensures and drops one tenant's role and database. It
// must never include the password in its errors. ownerUID is the Tenant UID
// the database is bound to (security review 6.4, M4).
//
// Drop removes the database and role only when their ownership stamp
// carries ownerUID; a foreign-stamped or unstamped object is reported as
// skipped (not owned) without an error, and absent objects are a no-op
// (release-tenant-resources decision 3).
type DatabaseProvisioner interface {
	Ensure(ctx context.Context, name, password, ownerUID string) error
	Drop(ctx context.Context, name, ownerUID string) (pgprovision.DropResult, error)
}

// ProvisionerFactory builds a DatabaseProvisioner for an admin server and a
// per-tenant role connection limit. It is called on every reconcile, so
// admin Secret changes apply without a restart.
type ProvisionerFactory func(admin pgprovision.AdminConfig, connectionLimit int) DatabaseProvisioner

var _ DatabaseProvisioner = (*pgprovision.Provisioner)(nil)

// NewPostgresProvisioner is the production ProvisionerFactory.
func NewPostgresProvisioner(admin pgprovision.AdminConfig, connectionLimit int) DatabaseProvisioner {
	return pgprovision.New(admin, pgprovision.WithConnectionLimit(connectionLimit))
}

// dbConnectionLimit is the CONNECTION LIMIT of tenant roles; headscale's
// pool is rendered one below it (security review 6.4, H3).
func (r *TenantReconciler) dbConnectionLimit() int {
	if r.TenantDBConnectionLimit == 0 {
		return pgprovision.DefaultConnectionLimit
	}

	return r.TenantDBConnectionLimit
}

// refusedDatabaseErrors are provisioner errors only an operator action
// resolves; they are reported as DatabaseRefused and not retried with
// backoff.
var refusedDatabaseErrors = []error{
	pgprovision.ErrInvalidIdentifier,
	pgprovision.ErrInvalidPassword,
	pgprovision.ErrInvalidOwner,
	pgprovision.ErrInvalidConnectionLimit,
	pgprovision.ErrForeignDatabase,
	pgprovision.ErrCapacity,
}

func isRefusedDatabaseError(err error) bool {
	for _, target := range refusedDatabaseErrors {
		if errors.Is(err, target) {
			return true
		}
	}

	return false
}

// ensureDatabase provisions role and database hs_<name> on the admin
// server, then writes the headscale-db Secret into the tenant namespace.
//
// Password stability: a valid password already in headscale-db is reused
// and re-asserted on the role, but only when the Secret carries this
// Tenant's UID annotation (security review 6.4, N7: a Secret planted before
// the operator wrote it must not choose the role password); otherwise a new
// one is generated, set on the role, and only then written to the Secret.
// If the Secret write fails the next reconcile generates and sets another
// password, so the role and the Secret always converge.
//
// The database is bound to the Tenant UID: a database stamped with another
// UID is refused (DatabaseRefused) without touching the role (M4).
//
// The password is never put in a condition message, an event or a log.
func (r *TenantReconciler) ensureDatabase(ctx context.Context, tenant *tenancyv1alpha1.Tenant) stageResult {
	ids := naming.Derive(tenant.Name)

	admin, res := r.loadAdminConfig(ctx)
	if !res.ok {
		return res
	}

	existing, password, res := r.tenantDatabasePassword(ctx, ids.Namespace, string(tenant.UID))
	if !res.ok {
		return res
	}

	factory := r.NewProvisioner
	if factory == nil {
		factory = NewPostgresProvisioner
	}

	if admin.DBName != pgprovision.DefaultDBName {
		logf.FromContext(ctx).V(1).Info("admin dbname is not the default maintenance database; "+
			"PUBLIC CONNECT on postgres and template1 is left unchanged", "dbname", admin.DBName)
	}

	if err := factory(admin, r.dbConnectionLimit()).Ensure(ctx, ids.DatabaseName, password, string(tenant.UID)); err != nil {
		if isRefusedDatabaseError(err) {
			return stageResult{
				reason:       tenancyv1alpha1.ReasonDatabaseRefused,
				message:      err.Error(),
				requeueAfter: permanentFailureRequeue,
			}
		}

		return stageResult{
			reason:  tenancyv1alpha1.ReasonDatabaseUnavailable,
			message: fmt.Sprintf("provision database %s on %s: %v", ids.DatabaseName, admin.Address(), err),
			err:     fmt.Errorf("provision database %s: %w", ids.DatabaseName, err),
		}
	}

	desired := DatabaseSecret(ids.Namespace, tenant, admin, ids.DatabaseName, password)
	if res := r.writeDatabaseSecret(ctx, existing, desired); !res.ok {
		return res
	}

	logf.FromContext(ctx).V(1).Info("tenant database converged", "database", ids.DatabaseName, "server", admin.Address())

	return succeeded(fmt.Sprintf("database %s on %s; credentials in Secret %s/%s",
		ids.DatabaseName, admin.Address(), ids.Namespace, DatabaseSecretName))
}

// loadAdminConfig reads and parses the operator-supplied admin Secret. It
// reads uncached: Secrets are deliberately not in the manager's cache.
func (r *TenantReconciler) loadAdminConfig(ctx context.Context) (pgprovision.AdminConfig, stageResult) {
	if r.AdminSecret.Name == "" {
		return pgprovision.AdminConfig{}, stageResult{
			reason:       tenancyv1alpha1.ReasonAdminSecretNotConfigured,
			message:      "the operator has no Postgres admin Secret configured (--postgres-admin-secret)",
			requeueAfter: permanentFailureRequeue,
		}
	}

	ref := r.AdminSecret.String()
	secret := &corev1.Secret{}

	err := r.APIReader.Get(ctx, r.AdminSecret, secret)
	switch {
	case apierrors.IsNotFound(err):
		return pgprovision.AdminConfig{}, stageResult{
			reason:       tenancyv1alpha1.ReasonAdminSecretMissing,
			message:      fmt.Sprintf("postgres admin Secret %s not found", ref),
			requeueAfter: adminSecretRequeue,
		}
	case err != nil:
		return pgprovision.AdminConfig{}, apiError("get postgres admin Secret "+ref, err)
	}

	admin, err := pgprovision.ParseAdminSecret(secret.Data)
	if err != nil {
		// The parse error names keys, never values.
		return pgprovision.AdminConfig{}, stageResult{
			reason:       tenancyv1alpha1.ReasonAdminSecretInvalid,
			message:      fmt.Sprintf("postgres admin Secret %s: %v", ref, err),
			requeueAfter: adminSecretRequeue,
		}
	}

	return admin, succeeded("")
}

// tenantDatabasePassword returns the existing headscale-db Secret (nil if
// absent) and the password to assert: the stored one when it is a valid
// generated password in a Secret stamped with ownerUID, otherwise a fresh
// one.
func (r *TenantReconciler) tenantDatabasePassword(ctx context.Context, namespace, ownerUID string) (*corev1.Secret, string, stageResult) {
	existing := &corev1.Secret{}

	err := r.APIReader.Get(ctx, client.ObjectKey{Namespace: namespace, Name: DatabaseSecretName}, existing)
	switch {
	case apierrors.IsNotFound(err):
		return nil, pgprovision.GeneratePassword(), succeeded("")
	case err != nil:
		return nil, "", apiError(fmt.Sprintf("get Secret %s/%s", namespace, DatabaseSecretName), err)
	}

	if existing.Annotations[tenancyv1alpha1.AnnotationTenantUID] != ownerUID {
		logf.FromContext(ctx).Info("tenant database Secret is not stamped with this Tenant's UID; "+
			"ignoring its password and generating a new one",
			"namespace", namespace, "secret", DatabaseSecretName)

		return existing, pgprovision.GeneratePassword(), succeeded("")
	}

	if stored := string(existing.Data[DatabaseKeyPass]); pgprovision.ValidatePassword(stored) == nil {
		return existing, stored, succeeded("")
	}

	logf.FromContext(ctx).Info("tenant database Secret has no usable password; generating a new one",
		"namespace", namespace, "secret", DatabaseSecretName)

	return existing, pgprovision.GeneratePassword(), succeeded("")
}

// writeDatabaseSecret creates headscale-db or brings its data, labels and
// annotations in line with desired, leaving other labels and annotations
// untouched.
func (r *TenantReconciler) writeDatabaseSecret(ctx context.Context, existing, desired *corev1.Secret) stageResult {
	ref := desired.Namespace + "/" + desired.Name

	if existing == nil {
		if err := r.Create(ctx, desired); err != nil {
			return apiError("create Secret "+ref, err)
		}

		logf.FromContext(ctx).Info("created tenant database Secret", "namespace", desired.Namespace, "secret", desired.Name)

		return succeeded("")
	}

	if containsAll(existing.Labels, desired.Labels) && containsAll(existing.Annotations, desired.Annotations) &&
		equality.Semantic.DeepEqual(existing.Data, desired.Data) {
		return succeeded("")
	}

	updated := existing.DeepCopy()
	updated.Data = desired.Data
	updated.StringData = nil
	updated.Labels = merged(existing.Labels, desired.Labels)
	updated.Annotations = merged(existing.Annotations, desired.Annotations)

	if err := r.Update(ctx, updated); err != nil {
		return apiError("update Secret "+ref, err)
	}

	logf.FromContext(ctx).Info("updated tenant database Secret", "namespace", desired.Namespace, "secret", desired.Name)

	return succeeded("")
}

// DatabaseSecret renders the headscale-db Secret for a tenant. Tenant
// instances reach the same server address the operator uses. The Secret
// carries the Tenant UID annotation that later reconciles require before
// reusing its password.
func DatabaseSecret(namespace string, tenant *tenancyv1alpha1.Tenant, admin pgprovision.AdminConfig, database, password string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:        DatabaseSecretName,
			Namespace:   namespace,
			Labels:      tenantLabels(tenant.Name),
			Annotations: tenantUIDAnnotation(tenant),
		},
		Type: corev1.SecretTypeOpaque,
		Data: map[string][]byte{
			DatabaseKeyType: []byte(databaseTypePostgres),
			DatabaseKeyHost: []byte(admin.Host),
			DatabaseKeyPort: []byte(strconv.Itoa(admin.Port)),
			DatabaseKeyName: []byte(database),
			DatabaseKeyUser: []byte(database),
			DatabaseKeyPass: []byte(password),
			DatabaseKeySSL:  []byte(admin.SSLMode),
		},
	}
}
