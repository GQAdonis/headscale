package pgprovision

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

func TestDisableLogin_RefusesInvalidInputWithoutSQL(t *testing.T) {
	p := newTestProvisioner(t, refusingDialer(t))

	_, err := p.DisableLogin(context.Background(), `hs_a"; DROP ROLE x; --`, testOwnerUID)
	require.ErrorIs(t, err, ErrInvalidIdentifier)

	_, err = p.DisableLogin(context.Background(), "hs_gamma", "not-a-uid")
	require.ErrorIs(t, err, ErrInvalidOwner)
}

// Threat model L6: the role stamped for this Tenant is set NOLOGIN, and
// nothing else runs; repeating it is harmless.
func TestDisableLogin_StampedRole(t *testing.T) {
	fc := ownedFakeConn()
	p := newTestProvisioner(t, fc.dialer())

	for range 2 {
		disabled, err := p.DisableLogin(context.Background(), "hs_gamma", testOwnerUID)
		require.NoError(t, err)
		require.True(t, disabled)
	}

	require.Equal(t, []string{"ROLE?", "ALTER ROLE", "ROLE?", "ALTER ROLE"}, dropKinds(fc.stmts))
	require.True(t, fc.executed(`ALTER ROLE "hs_gamma" NOLOGIN`), fc.execs)
	require.True(t, fc.roleExists)
	require.Equal(t, 1, fc.roleSessions, "open sessions are left to the purge")
}

// A role stamped for another Tenant, an unstamped role and an absent role
// are left untouched.
func TestDisableLogin_NotOwnedUntouched(t *testing.T) {
	for name, fc := range map[string]*fakeConn{
		"foreign stamp": func() *fakeConn { fc := ownedFakeConn(); fc.roleComment = OwnerComment(foreignOwnerUID); return fc }(),
		"no stamp":      func() *fakeConn { fc := ownedFakeConn(); fc.roleComment = ""; return fc }(),
		"absent":        newFakeConn(),
	} {
		t.Run(name, func(t *testing.T) {
			p := newTestProvisioner(t, fc.dialer())

			disabled, err := p.DisableLogin(context.Background(), "hs_gamma", testOwnerUID)
			require.NoError(t, err)
			require.False(t, disabled)
			require.False(t, fc.touchedRole(), fc.stmts)
		})
	}
}

// Errors never carry the admin password.
func TestDisableLogin_ErrorsOmitCredentials(t *testing.T) {
	p := newTestProvisioner(t, func(_ context.Context, cfg *pgx.ConnConfig) (conn, error) {
		return nil, errors.New("dial failed for password " + cfg.Password)
	})

	_, err := p.DisableLogin(context.Background(), "hs_gamma", testOwnerUID)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "s3cret-admin-password")

	fc := ownedFakeConn()
	fc.execErrs = map[string]error{"ALTER ROLE": errors.New("permission denied")}
	p = newTestProvisioner(t, fc.dialer())

	disabled, err := p.DisableLogin(context.Background(), "hs_gamma", testOwnerUID)
	require.Error(t, err)
	require.False(t, disabled)
}
