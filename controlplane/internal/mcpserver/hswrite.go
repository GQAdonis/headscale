package mcpserver

import (
	"context"
	"fmt"
	"time"

	clientv1 "github.com/juanfont/headscale/gen/client/v1"
)

type (
	userCreateArgs struct {
		TargetArg
		Name        string `json:"name" jsonschema:"New user name."`
		DisplayName string `json:"display_name,omitempty" jsonschema:"Optional display name."`
		Email       string `json:"email,omitempty" jsonschema:"Optional email address."`
	}
	userRenameArgs struct {
		TargetArg
		UserID  string `json:"user_id" jsonschema:"Numeric user id."`
		NewName string `json:"new_name" jsonschema:"New user name."`
	}
	userDeleteArgs struct {
		TargetArg
		UserID  string `json:"user_id" jsonschema:"Numeric user id."`
		Confirm string `json:"confirm" jsonschema:"Must equal the user's current name exactly; guards against deleting the wrong user."`
	}
	nodeRenameArgs struct {
		TargetArg
		NodeID  string `json:"node_id" jsonschema:"Numeric node id."`
		NewName string `json:"new_name" jsonschema:"New given name (a DNS label)."`
	}
	nodeExpireArgs struct {
		TargetArg
		NodeID string `json:"node_id" jsonschema:"Numeric node id."`
		Expiry string `json:"expiry,omitempty" jsonschema:"RFC 3339 time to expire at; omit to expire now."`
	}
	nodeDeleteArgs struct {
		TargetArg
		NodeID  string `json:"node_id" jsonschema:"Numeric node id."`
		Confirm string `json:"confirm" jsonschema:"Must equal the node's given name exactly; guards against deleting the wrong node."`
	}
	nodeSetTagsArgs struct {
		TargetArg
		NodeID string   `json:"node_id" jsonschema:"Numeric node id."`
		Tags   []string `json:"tags" jsonschema:"Complete tag list with at least one tag, each like tag:server. A tagged node cannot be made untagged again."`
	}
	nodeApproveRoutesArgs struct {
		TargetArg
		NodeID string   `json:"node_id" jsonschema:"Numeric node id."`
		Routes []string `json:"routes" jsonschema:"Complete list of approved routes as CIDR prefixes; an empty list revokes all."`
	}
)

func registerHeadscaleWrite(s *Server) {
	addHeadscaleTool(s, toolSpec{name: "user_create", mutating: true, description: "Create a headscale user."}, userCreate)
	addHeadscaleTool(s, toolSpec{name: "user_rename", mutating: true, description: "Rename a headscale user by numeric id."}, userRename)
	addHeadscaleTool(s, toolSpec{name: "user_delete", mutating: true, destructive: true, description: "Delete a headscale user by numeric id; confirm must equal the user's name."}, userDelete)
	addHeadscaleTool(s, toolSpec{name: "node_rename", mutating: true, description: "Change a node's given name."}, nodeRename)
	addHeadscaleTool(s, toolSpec{name: "node_expire", mutating: true, description: "Expire a node's key now or at a given time, forcing it to re-authenticate."}, nodeExpire)
	addHeadscaleTool(s, toolSpec{name: "node_delete", mutating: true, destructive: true, description: "Delete a node by numeric id; confirm must equal the node's given name."}, nodeDelete)
	addHeadscaleTool(s, toolSpec{name: "node_set_tags", mutating: true, description: "Replace a node's tags (at least one); this makes it a tagged node, which cannot be made untagged again."}, nodeSetTags)
	addHeadscaleTool(s, toolSpec{name: "node_approve_routes", mutating: true, privileged: true, description: "Replace the set of subnet or exit routes approved for a node."}, nodeApproveRoutes)
	registerKeyAndPolicyTools(s)
}

func required(name, value string) error {
	if value == "" {
		return fmt.Errorf("%w: %s is required", ErrInvalidArgument, name)
	}

	return nil
}

func optional(v string) *string {
	if v == "" {
		return nil
	}

	return &v
}

func userCreate(ctx context.Context, t *target, in userCreateArgs) (any, error) {
	const op = "create user"

	if err := required("name", in.Name); err != nil {
		return nil, err
	}

	resp, err := t.api.V1().CreateUserWithResponse(ctx, clientv1.CreateUserJSONRequestBody{
		Name:        &in.Name,
		DisplayName: optional(in.DisplayName),
		Email:       optional(in.Email),
	})
	if err != nil {
		return nil, transport(op, err)
	}

	if err := check(op, resp.StatusCode(), resp.ApplicationproblemJSONDefault); err != nil {
		return nil, err
	}

	if resp.JSON200 == nil {
		return nil, malformed(op)
	}

	return map[string]any{"user": userFrom(resp.JSON200.User)}, nil
}

func userRename(ctx context.Context, t *target, in userRenameArgs) (any, error) {
	const op = "rename user"

	if err := numericID("user_id", in.UserID); err != nil {
		return nil, err
	}

	if err := required("new_name", in.NewName); err != nil {
		return nil, err
	}

	resp, err := t.api.V1().RenameUserWithResponse(ctx, in.UserID, in.NewName)
	if err != nil {
		return nil, transport(op, err)
	}

	if err := check(op, resp.StatusCode(), resp.ApplicationproblemJSONDefault); err != nil {
		return nil, err
	}

	if resp.JSON200 == nil {
		return nil, malformed(op)
	}

	return map[string]any{"user": userFrom(resp.JSON200.User)}, nil
}

// findUser returns the user with id, or ErrNotFound-wrapped error.
func findUser(ctx context.Context, t *target, id string) (clientv1.User, error) {
	users, err := listUsers(ctx, t, &clientv1.ListUsersParams{Id: &id})
	if err != nil {
		return clientv1.User{}, err
	}

	for _, u := range users {
		if u.Id == id {
			return u, nil
		}
	}

	return clientv1.User{}, fmt.Errorf("user %q: %w", id, ErrNotFound)
}

func userDelete(ctx context.Context, t *target, in userDeleteArgs) (any, error) {
	const op = "delete user"

	if err := numericID("user_id", in.UserID); err != nil {
		return nil, err
	}

	user, err := findUser(ctx, t, in.UserID)
	if err != nil {
		return nil, err
	}

	if err := requireConfirm(in.Confirm, user.Name, "user name"); err != nil {
		return nil, err
	}

	resp, err := t.api.V1().DeleteUserWithResponse(ctx, in.UserID)
	if err != nil {
		return nil, transport(op, err)
	}

	if err := check(op, resp.StatusCode(), resp.ApplicationproblemJSONDefault); err != nil {
		return nil, err
	}

	return map[string]any{"deleted": true, "user_id": in.UserID, "name": user.Name}, nil
}

func nodeRename(ctx context.Context, t *target, in nodeRenameArgs) (any, error) {
	const op = "rename node"

	if err := numericID("node_id", in.NodeID); err != nil {
		return nil, err
	}

	if err := required("new_name", in.NewName); err != nil {
		return nil, err
	}

	resp, err := t.api.V1().RenameNodeWithResponse(ctx, in.NodeID, in.NewName)
	if err != nil {
		return nil, transport(op, err)
	}

	return nodeResult(op, resp.StatusCode(), resp.ApplicationproblemJSONDefault, resp.JSON200)
}

// nodeResult finishes every call that answers with the changed node.
func nodeResult(op string, code int, problem *clientv1.ErrorModel, body *clientv1.NodeOutputBody) (any, error) {
	if err := check(op, code, problem); err != nil {
		return nil, err
	}

	if body == nil {
		return nil, malformed(op)
	}

	return map[string]any{"node": nodeFrom(body.Node)}, nil
}

func parseTime(name, value string) (*time.Time, error) {
	if value == "" {
		return nil, nil //nolint:nilnil // an absent optional time.
	}

	ts, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return nil, fmt.Errorf("%w: %s must be an RFC 3339 time: %w", ErrInvalidArgument, name, err)
	}

	return &ts, nil
}

func nodeExpire(ctx context.Context, t *target, in nodeExpireArgs) (any, error) {
	const op = "expire node"

	if err := numericID("node_id", in.NodeID); err != nil {
		return nil, err
	}

	expiry, err := parseTime("expiry", in.Expiry)
	if err != nil {
		return nil, err
	}

	resp, err := t.api.V1().ExpireNodeWithResponse(ctx, in.NodeID, clientv1.ExpireNodeJSONRequestBody{Expiry: expiry})
	if err != nil {
		return nil, transport(op, err)
	}

	return nodeResult(op, resp.StatusCode(), resp.ApplicationproblemJSONDefault, resp.JSON200)
}

func nodeDelete(ctx context.Context, t *target, in nodeDeleteArgs) (any, error) {
	const op = "delete node"

	node, err := getNode(ctx, t, in.NodeID)
	if err != nil {
		return nil, err
	}

	if err := requireConfirm(in.Confirm, node.GivenName, "node given name"); err != nil {
		return nil, err
	}

	resp, err := t.api.V1().DeleteNodeWithResponse(ctx, in.NodeID)
	if err != nil {
		return nil, transport(op, err)
	}

	if err := check(op, resp.StatusCode(), resp.ApplicationproblemJSONDefault); err != nil {
		return nil, err
	}

	return map[string]any{"deleted": true, "node_id": in.NodeID, "givenName": node.GivenName}, nil
}

func nonNil(v []string) []string {
	if v == nil {
		return []string{}
	}

	return v
}

func nodeSetTags(ctx context.Context, t *target, in nodeSetTagsArgs) (any, error) {
	const op = "set node tags"

	if err := numericID("node_id", in.NodeID); err != nil {
		return nil, err
	}

	if len(in.Tags) == 0 {
		return nil, fmt.Errorf("%w: tags must name at least one tag; a tagged node cannot be made untagged", ErrInvalidArgument)
	}

	tags := in.Tags

	resp, err := t.api.V1().SetTagsWithResponse(ctx, in.NodeID, clientv1.SetTagsJSONRequestBody{Tags: &tags})
	if err != nil {
		return nil, transport(op, err)
	}

	return nodeResult(op, resp.StatusCode(), resp.ApplicationproblemJSONDefault, resp.JSON200)
}

func nodeApproveRoutes(ctx context.Context, t *target, in nodeApproveRoutesArgs) (any, error) {
	const op = "approve node routes"

	if err := numericID("node_id", in.NodeID); err != nil {
		return nil, err
	}

	routes := nonNil(in.Routes)

	resp, err := t.api.V1().SetApprovedRoutesWithResponse(ctx, in.NodeID, clientv1.SetApprovedRoutesJSONRequestBody{Routes: &routes})
	if err != nil {
		return nil, transport(op, err)
	}

	return nodeResult(op, resp.StatusCode(), resp.ApplicationproblemJSONDefault, resp.JSON200)
}
