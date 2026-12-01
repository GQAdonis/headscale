package mcpserver

import (
	"context"
	"fmt"
	"net/http"
	"time"

	clientv1 "github.com/juanfont/headscale/gen/client/v1"

	"github.com/juanfont/headscale/controlplane/internal/headscaleapi"
)

// maxDetailLen caps the server-supplied problem detail added to errors.
const maxDetailLen = 500

// check turns a non-200 answer into an error naming op and the status,
// plus the server's problem detail (for example why a policy is invalid).
func check(op string, code int, problem *clientv1.ErrorModel) error {
	if code == http.StatusOK {
		return nil
	}

	err := headscaleapi.StatusError(op, code)
	if problem == nil || problem.Detail == nil || *problem.Detail == "" {
		return err
	}

	detail := *problem.Detail
	if len(detail) > maxDetailLen {
		detail = detail[:maxDetailLen] + "..."
	}

	return fmt.Errorf("%w: %s", err, detail)
}

func malformed(op string) error { return fmt.Errorf("%s: %w", op, ErrMalformedResponse) }

func transport(op string, err error) error { return fmt.Errorf("%s: %w", op, err) }

// userOut is a headscale user as tools report it.
type userOut struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	DisplayName string    `json:"displayName,omitempty"`
	Email       string    `json:"email,omitempty"`
	Provider    string    `json:"provider,omitempty"`
	CreatedAt   time.Time `json:"createdAt"`
}

func userFrom(u clientv1.User) userOut {
	return userOut{
		ID:          u.Id,
		Name:        u.Name,
		DisplayName: u.DisplayName,
		Email:       u.Email,
		Provider:    u.Provider,
		CreatedAt:   u.CreatedAt,
	}
}

// nodeOut is a node as tools report it. The node's pre-auth key is left
// out entirely.
type nodeOut struct {
	ID              string     `json:"id"`
	GivenName       string     `json:"givenName"`
	Hostname        string     `json:"hostname"`
	User            string     `json:"user"`
	IPAddresses     []string   `json:"ipAddresses"`
	Online          bool       `json:"online"`
	LastSeen        *time.Time `json:"lastSeen,omitempty"`
	Expiry          *time.Time `json:"expiry,omitempty"`
	Ephemeral       bool       `json:"ephemeral"`
	Tags            []string   `json:"tags"`
	ApprovedRoutes  []string   `json:"approvedRoutes"`
	AvailableRoutes []string   `json:"availableRoutes"`
	SubnetRoutes    []string   `json:"subnetRoutes"`
	RegisterMethod  string     `json:"registerMethod"`
	CreatedAt       time.Time  `json:"createdAt"`
}

func nodeFrom(n clientv1.Node) nodeOut {
	return nodeOut{
		ID:              n.Id,
		GivenName:       n.GivenName,
		Hostname:        n.Name,
		User:            n.User.Name,
		IPAddresses:     n.IpAddresses,
		Online:          n.Online,
		LastSeen:        n.LastSeen,
		Expiry:          n.Expiry,
		Ephemeral:       n.Ephemeral,
		Tags:            n.Tags,
		ApprovedRoutes:  n.ApprovedRoutes,
		AvailableRoutes: n.AvailableRoutes,
		SubnetRoutes:    n.SubnetRoutes,
		RegisterMethod:  string(n.RegisterMethod),
		CreatedAt:       n.CreatedAt,
	}
}

// preAuthKeyOut is a pre-auth key without its key material.
type preAuthKeyOut struct {
	ID         string     `json:"id"`
	User       string     `json:"user,omitempty"`
	Reusable   bool       `json:"reusable"`
	Ephemeral  bool       `json:"ephemeral"`
	Used       bool       `json:"used"`
	Expiration *time.Time `json:"expiration,omitempty"`
	ACLTags    []string   `json:"aclTags"`
	CreatedAt  time.Time  `json:"createdAt"`
}

// apiKeyOut is an API key's public part.
type apiKeyOut struct {
	ID         string     `json:"id"`
	Prefix     string     `json:"prefix"`
	Expiration *time.Time `json:"expiration,omitempty"`
	CreatedAt  *time.Time `json:"createdAt,omitempty"`
	LastSeen   *time.Time `json:"lastSeen,omitempty"`
}

type (
	targetOnlyArgs struct {
		TargetArg
	}
	nodesListArgs struct {
		TargetArg
		User string `json:"user,omitempty" jsonschema:"Only list nodes owned by this user name."`
	}
	nodeIDArgs struct {
		TargetArg
		NodeID string `json:"node_id" jsonschema:"Numeric node id."`
	}
)

func registerHeadscaleRead(s *Server) {
	addHeadscaleTool(s, toolSpec{name: "health", description: "Check that the headscale instance is up, the admin key works and the database is reachable."}, health)
	addHeadscaleTool(s, toolSpec{name: "users_list", description: "List the users of the headscale instance."}, usersList)
	addHeadscaleTool(s, toolSpec{name: "nodes_list", description: "List the nodes (devices) of the headscale instance, optionally only one user's."}, nodesList)
	addHeadscaleTool(s, toolSpec{name: "node_get", description: "Show one node (device) by its numeric id."}, nodeGet)
	addHeadscaleTool(s, toolSpec{name: "preauthkeys_list", description: "List pre-auth keys (metadata only; key values are never returned)."}, preAuthKeysList)
	addHeadscaleTool(s, toolSpec{name: "apikeys_list", description: "List admin API keys by id and prefix (key values are never returned)."}, apiKeysList)
	addHeadscaleTool(s, toolSpec{name: "policy_get", description: "Show the headscale ACL policy currently in force."}, policyGet)
}

func health(ctx context.Context, t *target, _ targetOnlyArgs) (any, error) {
	const op = "health"

	resp, err := t.api.V1().HealthWithResponse(ctx)
	if err != nil {
		return nil, transport(op, err)
	}

	if err := check(op, resp.StatusCode(), resp.ApplicationproblemJSONDefault); err != nil {
		return nil, err
	}

	if resp.JSON200 == nil {
		return nil, malformed(op)
	}

	return map[string]bool{"healthy": true, "databaseConnectivity": resp.JSON200.DatabaseConnectivity}, nil
}

func listUsers(ctx context.Context, t *target, params *clientv1.ListUsersParams) ([]clientv1.User, error) {
	const op = "list users"

	resp, err := t.api.V1().ListUsersWithResponse(ctx, params)
	if err != nil {
		return nil, transport(op, err)
	}

	if err := check(op, resp.StatusCode(), resp.ApplicationproblemJSONDefault); err != nil {
		return nil, err
	}

	if resp.JSON200 == nil {
		return nil, malformed(op)
	}

	return resp.JSON200.Users, nil
}

func usersList(ctx context.Context, t *target, _ targetOnlyArgs) (any, error) {
	users, err := listUsers(ctx, t, &clientv1.ListUsersParams{})
	if err != nil {
		return nil, err
	}

	out := make([]userOut, 0, len(users))
	for _, u := range users {
		out = append(out, userFrom(u))
	}

	return map[string]any{"users": out}, nil
}

func nodesList(ctx context.Context, t *target, in nodesListArgs) (any, error) {
	const op = "list nodes"

	params := &clientv1.ListNodesParams{}
	if in.User != "" {
		params.User = &in.User
	}

	resp, err := t.api.V1().ListNodesWithResponse(ctx, params)
	if err != nil {
		return nil, transport(op, err)
	}

	if err := check(op, resp.StatusCode(), resp.ApplicationproblemJSONDefault); err != nil {
		return nil, err
	}

	if resp.JSON200 == nil {
		return nil, malformed(op)
	}

	out := make([]nodeOut, 0, len(resp.JSON200.Nodes))
	for _, n := range resp.JSON200.Nodes {
		out = append(out, nodeFrom(n))
	}

	return map[string]any{"nodes": out}, nil
}

func getNode(ctx context.Context, t *target, nodeID string) (clientv1.Node, error) {
	const op = "get node"

	if err := numericID("node_id", nodeID); err != nil {
		return clientv1.Node{}, err
	}

	resp, err := t.api.V1().GetNodeWithResponse(ctx, nodeID)
	if err != nil {
		return clientv1.Node{}, transport(op, err)
	}

	if err := check(op, resp.StatusCode(), resp.ApplicationproblemJSONDefault); err != nil {
		return clientv1.Node{}, err
	}

	if resp.JSON200 == nil {
		return clientv1.Node{}, malformed(op)
	}

	return resp.JSON200.Node, nil
}

func nodeGet(ctx context.Context, t *target, in nodeIDArgs) (any, error) {
	n, err := getNode(ctx, t, in.NodeID)
	if err != nil {
		return nil, err
	}

	return map[string]any{"node": nodeFrom(n)}, nil
}

func preAuthKeysList(ctx context.Context, t *target, _ targetOnlyArgs) (any, error) {
	const op = "list pre-auth keys"

	resp, err := t.api.V1().ListPreAuthKeysWithResponse(ctx)
	if err != nil {
		return nil, transport(op, err)
	}

	if err := check(op, resp.StatusCode(), resp.ApplicationproblemJSONDefault); err != nil {
		return nil, err
	}

	if resp.JSON200 == nil {
		return nil, malformed(op)
	}

	out := make([]preAuthKeyOut, 0, len(resp.JSON200.PreAuthKeys))
	for _, k := range resp.JSON200.PreAuthKeys {
		out = append(out, preAuthKeyFrom(k))
	}

	return map[string]any{"preAuthKeys": out}, nil
}

// preAuthKeyFrom copies everything but the key itself.
func preAuthKeyFrom(k clientv1.PreAuthKey) preAuthKeyOut {
	tags := k.AclTags
	if tags == nil {
		tags = []string{}
	}

	return preAuthKeyOut{
		ID:         k.Id,
		User:       k.User.Name,
		Reusable:   k.Reusable,
		Ephemeral:  k.Ephemeral,
		Used:       k.Used,
		Expiration: k.Expiration,
		ACLTags:    tags,
		CreatedAt:  k.CreatedAt,
	}
}

func apiKeysList(ctx context.Context, t *target, _ targetOnlyArgs) (any, error) {
	const op = "list api keys"

	resp, err := t.api.V1().ListApiKeysWithResponse(ctx)
	if err != nil {
		return nil, transport(op, err)
	}

	if err := check(op, resp.StatusCode(), resp.ApplicationproblemJSONDefault); err != nil {
		return nil, err
	}

	if resp.JSON200 == nil {
		return nil, malformed(op)
	}

	out := make([]apiKeyOut, 0, len(resp.JSON200.ApiKeys))
	for _, k := range resp.JSON200.ApiKeys {
		out = append(out, apiKeyOut{ID: k.Id, Prefix: k.Prefix, Expiration: k.Expiration, CreatedAt: k.CreatedAt, LastSeen: k.LastSeen})
	}

	return map[string]any{"apiKeys": out}, nil
}

func policyGet(ctx context.Context, t *target, _ targetOnlyArgs) (any, error) {
	const op = "get policy"

	resp, err := t.api.V1().GetPolicyWithResponse(ctx)
	if err != nil {
		return nil, transport(op, err)
	}

	if err := check(op, resp.StatusCode(), resp.ApplicationproblemJSONDefault); err != nil {
		return nil, err
	}

	if resp.JSON200 == nil {
		return nil, malformed(op)
	}

	return map[string]any{"policy": resp.JSON200.Policy, "updatedAt": resp.JSON200.UpdatedAt}, nil
}
