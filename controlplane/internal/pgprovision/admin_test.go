package pgprovision

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func validAdminData() map[string][]byte {
	return map[string][]byte{
		AdminKeyHost:     []byte("postgres.controlplane-postgres.svc.cluster.local"),
		AdminKeyPort:     []byte("5433"),
		AdminKeyUser:     []byte("postgres"),
		AdminKeyPassword: []byte("s3cret-admin-password"),
		AdminKeySSLMode:  []byte("disable"),
		AdminKeyDBName:   []byte("maintenance"),
	}
}

func TestParseAdminSecret(t *testing.T) {
	cfg, err := ParseAdminSecret(validAdminData())
	require.NoError(t, err)
	require.Equal(t, AdminConfig{
		Host:     "postgres.controlplane-postgres.svc.cluster.local",
		Port:     5433,
		User:     "postgres",
		Password: "s3cret-admin-password",
		SSLMode:  "disable",
		DBName:   "maintenance",
	}, cfg)
}

func TestParseAdminSecretDefaults(t *testing.T) {
	data := validAdminData()
	delete(data, AdminKeyPort)
	delete(data, AdminKeySSLMode)
	delete(data, AdminKeyDBName)
	data[AdminKeyHost] = []byte("  db.example\n")

	cfg, err := ParseAdminSecret(data)
	require.NoError(t, err)
	require.Equal(t, "db.example", cfg.Host)
	require.Equal(t, DefaultPort, cfg.Port)
	require.Equal(t, DefaultSSLMode, cfg.SSLMode)
	require.Equal(t, DefaultDBName, cfg.DBName)
}

func TestParseAdminSecretRejects(t *testing.T) {
	tests := []struct {
		name     string
		mutate   func(map[string][]byte)
		contains string
	}{
		{name: "missing host", mutate: func(d map[string][]byte) { delete(d, AdminKeyHost) }, contains: "host"},
		{name: "missing user and password", mutate: func(d map[string][]byte) {
			delete(d, AdminKeyUser)
			d[AdminKeyPassword] = nil
		}, contains: "password, user"},
		{name: "port not numeric", mutate: func(d map[string][]byte) { d[AdminKeyPort] = []byte("abc") }, contains: "port"},
		{name: "port out of range", mutate: func(d map[string][]byte) { d[AdminKeyPort] = []byte("70000") }, contains: "port"},
		{name: "unknown sslmode", mutate: func(d map[string][]byte) { d[AdminKeySSLMode] = []byte("maybe") }, contains: "sslmode"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := validAdminData()
			tt.mutate(data)

			_, err := ParseAdminSecret(data)
			require.ErrorIs(t, err, ErrAdminSecretInvalid)
			require.Contains(t, err.Error(), tt.contains)
			require.NotContains(t, err.Error(), "s3cret-admin-password")
		})
	}
}

func TestPasswordIsRedactedWhenFormatted(t *testing.T) {
	cfg, err := ParseAdminSecret(validAdminData())
	require.NoError(t, err)

	for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
		require.NotContains(t, fmt.Sprintf(verb, cfg), "s3cret-admin-password", verb)
	}
}

func TestConnConfigCarriesPasswordOutsideConnString(t *testing.T) {
	cfg, err := ParseAdminSecret(validAdminData())
	require.NoError(t, err)

	cc, err := cfg.adminConnConfig("hs_alpha")
	require.NoError(t, err)

	require.Equal(t, "s3cret-admin-password", cc.Password)
	require.Equal(t, "postgres", cc.User)
	require.Equal(t, "hs_alpha", cc.Database)
	require.Equal(t, uint16(5433), cc.Port)
	require.NotContains(t, cc.ConnString(), "s3cret-admin-password")
	require.Nil(t, cc.TLSConfig, "sslmode=disable must not configure TLS")
}

// Review 6.4 N1: every provisioner session is bounded server side.
func TestConnConfigSetsStatementAndLockTimeouts(t *testing.T) {
	admin, err := ParseAdminSecret(validAdminData())
	require.NoError(t, err)

	cfg, err := admin.adminConnConfig("postgres")
	require.NoError(t, err)
	require.Equal(t, "30s", cfg.RuntimeParams["statement_timeout"])
	require.Equal(t, "10s", cfg.RuntimeParams["lock_timeout"])
}

// Security review R-02: admin sessions pin the GUCs a database owner could
// otherwise set for them with ALTER DATABASE ... SET; tenant sessions
// (connConfig) are left at the server's defaults.
func TestAdminConnConfigPinsSessionSettings(t *testing.T) {
	admin, err := ParseAdminSecret(validAdminData())
	require.NoError(t, err)

	for _, database := range []string{"postgres", "hs_bravo"} {
		cfg, err := admin.adminConnConfig(database)
		require.NoError(t, err)
		require.Equal(t, "off", cfg.RuntimeParams["default_transaction_read_only"], database)
		require.Equal(t, "pg_catalog", cfg.RuntimeParams["search_path"], database)
	}

	tenant, err := admin.connConfig("hs_alpha", Password("tenant-password"), "hs_alpha")
	require.NoError(t, err)
	require.NotContains(t, tenant.RuntimeParams, "default_transaction_read_only")
	require.NotContains(t, tenant.RuntimeParams, "search_path")
}
