package access

import (
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	samID  = "https://oauth.example.com/sam-1"
	alexID = "https://oauth.example.com/alex-2"

	ownOnly = `{"src":["autogroup:member"],"dst":["autogroup:self"],"ip":["*"]}`
)

func users() []User {
	return []User{
		{Name: "alpha"},
		{Name: "sam", Email: "sam@example.com", ProviderID: samID},
		{Name: "alex", Email: "alex@example.com", ProviderID: alexID},
	}
}

func compile(t *testing.T, rules Rules, users []User) Result {
	t.Helper()

	rules.TenantUser = "alpha"
	res, err := Compile(rules, users)
	require.NoError(t, err)

	return res
}

func TestEmptySettingAllowsOwnDevicesOnly(t *testing.T) {
	require.Equal(t, Result{Policy: `{"grants":[` + ownOnly + `]}`}, compile(t, Rules{}, users()))
}

func TestAdministratorsAndShares(t *testing.T) {
	res := compile(t, Rules{
		Administrators: []string{"sam@example.com"},
		Shares:         []Share{{People: []string{"alex@example.com"}, DevicesOf: []string{"sam@example.com"}, TenantDevices: true}},
	}, users())

	require.Equal(t, `{"grants":[`+ownOnly+
		`,{"src":["`+samID+`@"],"dst":["*"],"ip":["*"]}`+
		`,{"src":["`+alexID+`@"],"dst":["`+samID+`@","alpha@"],"ip":["*"]}]}`, res.Policy)
	require.Zero(t, res.NotJoined)
	require.False(t, res.TenantUserAmbiguous)
}

// A person who picked an administrator's address, or the tenant's name, as
// their username gets nothing from it.
func TestUsernamesGiveNoAccess(t *testing.T) {
	impostor := User{Name: "boss@example.com", Email: "mallory@example.com", ProviderID: "https://oauth.example.com/m"}
	res := compile(t, Rules{Administrators: []string{"boss@example.com"}}, append(users(), impostor))

	require.Equal(t, `{"grants":[`+ownOnly+`]}`, res.Policy)
	require.Equal(t, 1, res.NotJoined)

	impostor.Name = "alpha"
	share := Rules{Shares: []Share{{People: []string{"sam@example.com"}, TenantDevices: true}}}

	for _, list := range [][]User{append(users(), impostor), append(users()[1:], impostor)} {
		res = compile(t, share, list)
		require.Equal(t, `{"grants":[`+ownOnly+`]}`, res.Policy)
		require.True(t, res.TenantUserAmbiguous)
	}
}

// An address on a user the instance created itself was never verified.
func TestLocalUserIsNoPerson(t *testing.T) {
	res := compile(t, Rules{Administrators: []string{"boss@example.com"}}, []User{{Name: "alpha"}, {Name: "x", Email: "boss@example.com"}})

	require.Equal(t, 1, res.NotJoined)
	require.NotContains(t, res.Policy, `"dst":["*"]`)
}

func TestPolicyDoesNotDependOnUserOrder(t *testing.T) {
	rules := Rules{Administrators: []string{"alex@example.com", "sam@example.com"}}
	u := users()

	require.Equal(t, compile(t, rules, u).Policy, compile(t, rules, []User{u[2], u[1], u[0]}).Policy)
}
