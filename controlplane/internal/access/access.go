// Package access turns a tenant's access setting (spec.access) into the
// policy document its headscale instance enforces.
//
// It is pure: no Kubernetes or network access.
//
// People are written into the policy by the permanent identity their sign-in
// service gave them, never by email address. headscale falls back to
// matching a token against usernames when no email address matches, and at
// many services people choose their own username: a person called
// "boss@example.com" would hold the rights of boss@example.com until the
// real one had signed in.
package access

import (
	"encoding/json"
	"fmt"
	"slices"
)

// User is a user of the instance.
type User struct {
	Name string
	// Email is set by headscale only from a verified address.
	Email string
	// ProviderID is the identity at the sign-in service; empty for users
	// created on the instance.
	ProviderID string
}

// Share lets People reach the devices of DevicesOf, and the tenant's own
// devices when TenantDevices is set.
type Share struct {
	People        []string
	DevicesOf     []string
	TenantDevices bool
}

// Rules is the access setting of one tenant.
type Rules struct {
	// TenantUser owns the devices joined with a key or a command.
	TenantUser     string
	Administrators []string
	Shares         []Share
}

// Result is a compiled setting.
type Result struct {
	// Policy is the document. Equal input gives equal text.
	Policy string
	// NotJoined counts the people named in the rules who have not signed in
	// yet. Their rules are left out until they do.
	NotJoined int
	// TenantUserAmbiguous means shares of the tenant's own devices were
	// left out because the name does not identify one user.
	TenantUserAmbiguous bool
}

type document struct {
	Grants []grant `json:"grants"`
}

type grant struct {
	Src []string `json:"src"`
	Dst []string `json:"dst"`
	IP  []string `json:"ip"`
}

func allow(src, dst []string) grant {
	return grant{Src: src, Dst: dst, IP: []string{"*"}}
}

// Compile builds the policy for the users the instance has now.
func Compile(rules Rules, users []User) (Result, error) {
	c := compiler{users: users, notJoined: map[string]bool{}}

	doc := document{Grants: []grant{allow([]string{"autogroup:member"}, []string{"autogroup:self"})}}

	if admins := c.people(rules.Administrators); len(admins) > 0 {
		doc.Grants = append(doc.Grants, allow(admins, []string{"*"}))
	}

	tenantUser, tenantUserOK := c.tenantUser(rules.TenantUser)
	ambiguous := false

	for _, share := range rules.Shares {
		src, dst := c.people(share.People), c.people(share.DevicesOf)

		if share.TenantDevices {
			if tenantUserOK {
				dst = append(dst, tenantUser)
			} else {
				ambiguous = true
			}
		}

		if len(src) > 0 && len(dst) > 0 {
			doc.Grants = append(doc.Grants, allow(src, dst))
		}
	}

	policy, err := json.Marshal(doc)
	if err != nil {
		return Result{}, fmt.Errorf("marshal policy: %w", err)
	}

	return Result{Policy: string(policy), NotJoined: len(c.notJoined), TenantUserAmbiguous: ambiguous}, nil
}

type compiler struct {
	users     []User
	notJoined map[string]bool
}

// people returns the policy tokens of the given addresses. One address can
// have several identities, for example after the tenant changed its service.
func (c *compiler) people(emails []string) []string {
	var tokens []string

	for _, email := range emails {
		found := false

		for _, u := range c.users {
			if u.ProviderID != "" && u.Email == email {
				tokens = append(tokens, token(u.ProviderID))
				found = true
			}
		}

		if !found {
			c.notJoined[email] = true
		}
	}

	slices.Sort(tokens)

	return slices.Compact(tokens)
}

// tenantUser returns the token of the instance's own user called name. It
// has no permanent identity to go by, so the name must be its alone.
func (c *compiler) tenantUser(name string) (string, bool) {
	var matches []User

	for _, u := range c.users {
		if u.Name == name {
			matches = append(matches, u)
		}
	}

	if len(matches) != 1 || matches[0].ProviderID != "" {
		return "", false
	}

	return token(name), true
}

// token names a user in a policy. headscale takes anything with an "@" for a
// user and drops one from the end.
func token(id string) string { return id + "@" }
