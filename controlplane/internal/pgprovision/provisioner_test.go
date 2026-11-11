package pgprovision

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

// refusingDialer fails the test if the provisioner tries to connect.
func refusingDialer(t *testing.T) dialFunc {
	t.Helper()

	return func(context.Context, *pgx.ConnConfig) (conn, error) {
		t.Error("provisioner connected to postgres for input it must refuse")

		return nil, errors.New("unexpected dial")
	}
}

func newTestProvisioner(t *testing.T, dial dialFunc) *Provisioner {
	t.Helper()

	admin, err := ParseAdminSecret(validAdminData())
	require.NoError(t, err)

	return &Provisioner{admin: admin, dial: dial}
}

// Spec "Injection-safe identifiers / Unexpected identifier refused": an
// identifier with a quote or semicolon returns an error before any SQL.
func TestEnsureRefusesUnsafeIdentifierWithoutSQL(t *testing.T) {
	p := newTestProvisioner(t, refusingDialer(t))

	for _, name := range []string{`hs_a"; DROP DATABASE postgres; --`, "hs_a;b", "hs_a'b", "postgres", ""} {
		err := p.Ensure(context.Background(), name, GeneratePassword())
		require.ErrorIs(t, err, ErrInvalidIdentifier, name)
	}
}

func TestEnsureRefusesWeakPasswordWithoutSQL(t *testing.T) {
	p := newTestProvisioner(t, refusingDialer(t))

	err := p.Ensure(context.Background(), "hs_alpha", "short")
	require.ErrorIs(t, err, ErrInvalidPassword)
}

func TestEnsureDialErrorOmitsCredentials(t *testing.T) {
	password := GeneratePassword()

	p := newTestProvisioner(t, func(_ context.Context, cfg *pgx.ConnConfig) (conn, error) {
		// A driver error that (hypothetically) echoed the password.
		return nil, errors.New("dial failed for password " + cfg.Password)
	})

	err := p.Ensure(context.Background(), "hs_alpha", password)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "s3cret-admin-password")
	require.NotContains(t, err.Error(), password)
	require.Contains(t, err.Error(), "connect to postgres")
}
