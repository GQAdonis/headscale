package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/juanfont/headscale/controlplane/internal/headscaleapi"
)

// keysPath is the v2 keys resource of the single headscale tailnet ("-").
const keysPath = "/api/v2/tailnet/-/keys"

// keyTypeClient marks an OAuth client on the v2 keys resource.
const keyTypeClient = "client"

// v2Key is the subset of the v2 Key the tools read.
type v2Key struct {
	ID          string     `json:"id"`
	KeyType     string     `json:"keyType"`
	Key         string     `json:"key,omitempty"`
	Description string     `json:"description,omitempty"`
	Created     time.Time  `json:"created"`
	Expires     *time.Time `json:"expires,omitempty"`
	Revoked     *time.Time `json:"revoked,omitempty"`
	Invalid     bool       `json:"invalid"`
	Scopes      []string   `json:"scopes,omitempty"`
	Tags        []string   `json:"tags,omitempty"`
}

// oauthClientOut is an OAuth client without its secret.
type oauthClientOut struct {
	ID          string     `json:"id"`
	Description string     `json:"description,omitempty"`
	Scopes      []string   `json:"scopes"`
	Tags        []string   `json:"tags"`
	Created     time.Time  `json:"created"`
	Expires     *time.Time `json:"expires,omitempty"`
	Revoked     *time.Time `json:"revoked,omitempty"`
	Invalid     bool       `json:"invalid"`
}

func oauthClientFrom(k v2Key) oauthClientOut {
	return oauthClientOut{
		ID:          k.ID,
		Description: k.Description,
		Scopes:      nonNil(k.Scopes),
		Tags:        nonNil(k.Tags),
		Created:     k.Created,
		Expires:     k.Expires,
		Revoked:     k.Revoked,
		Invalid:     k.Invalid,
	}
}

type (
	oauthClientCreateArgs struct {
		TargetArg
		Scopes      []string `json:"scopes" jsonschema:"OAuth scopes to grant, e.g. devices:core, auth_keys, policy_file, all:read."`
		Tags        []string `json:"tags,omitempty" jsonschema:"Tags the client may assign (each like tag:k8s-operator)."`
		Description string   `json:"description,omitempty" jsonschema:"Short description, at most 50 characters."`
		OutputFile  string   `json:"output_file" jsonschema:"Absolute path of a new file to write the client secret to (created with mode 0600; an existing file is never overwritten)."`
	}
	oauthClientDeleteArgs struct {
		TargetArg
		ClientID string `json:"client_id" jsonschema:"OAuth client id from oauth_clients_list."`
		Confirm  string `json:"confirm" jsonschema:"Must equal client_id exactly; guards against revoking the wrong client."`
	}
)

func registerV2(s *Server) {
	addHeadscaleTool(s, toolSpec{name: "oauth_clients_list", description: "List OAuth clients (v2 API; secrets are never returned)."}, oauthClientsList)
	addHeadscaleTool(s, toolSpec{name: "oauth_client_create", mutating: true, privileged: true, description: "Create an OAuth client for Tailscale-API tools such as the Terraform provider; the secret is written to output_file, never returned."}, oauthClientCreate)
	addHeadscaleTool(s, toolSpec{name: "oauth_client_delete", mutating: true, destructive: true, description: "Revoke an OAuth client by id; confirm must equal the client id."}, oauthClientDelete)
	addHeadscaleTool(s, toolSpec{name: "node_update_client", mutating: true, description: "Ask a connected node to update its Tailscale client (v2 API; needs remote updates allowed on the node)."}, nodeUpdateClient)
}

// v2Error is Tailscale's error body, used by the v2 API.
type v2Error struct {
	Message string `json:"message"`
}

// v2Do sends one v2 request with the admin key as Bearer and decodes a 200
// answer into out (when non-nil). Errors name op and the status, plus the
// server's message.
func v2Do(ctx context.Context, t *target, op, method, path string, body, out any) error {
	var reader io.Reader

	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("%s: encode request: %w", op, err)
		}

		reader = bytes.NewReader(buf)
	}

	req, err := http.NewRequestWithContext(ctx, method, t.api.BaseURL()+path, reader)
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}

	req.Header.Set("Authorization", "Bearer "+t.apiKey)
	req.Header.Set("Accept", "application/json")

	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := t.api.HTTPClient().Do(req)
	if err != nil {
		return transport(op, err)
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(resp.Body) // capped by the bounded client
	if err != nil {
		return transport(op, err)
	}

	return v2Decode(op, resp.StatusCode, data, out)
}

func v2Decode(op string, code int, data []byte, out any) error {
	if code != http.StatusOK {
		err := headscaleapi.StatusError(op, code)

		var body v2Error
		if json.Unmarshal(data, &body) == nil && body.Message != "" {
			msg := body.Message
			if len(msg) > maxDetailLen {
				msg = msg[:maxDetailLen] + "..."
			}

			return fmt.Errorf("%w: %s", err, msg)
		}

		return err
	}

	if out == nil {
		return nil
	}

	if err := json.Unmarshal(data, out); err != nil {
		return errors.Join(malformed(op), err)
	}

	return nil
}

func oauthClientsList(ctx context.Context, t *target, _ targetOnlyArgs) (any, error) {
	var body struct {
		Keys []v2Key `json:"keys"`
	}

	if err := v2Do(ctx, t, "list oauth clients", http.MethodGet, keysPath, nil, &body); err != nil {
		return nil, err
	}

	out := []oauthClientOut{}

	for _, k := range body.Keys {
		if k.KeyType == keyTypeClient {
			out = append(out, oauthClientFrom(k))
		}
	}

	return map[string]any{"oauthClients": out}, nil
}

func oauthClientCreate(ctx context.Context, t *target, in oauthClientCreateArgs) (any, error) {
	if len(in.Scopes) == 0 {
		return nil, fmt.Errorf("%w: scopes must name at least one scope", ErrInvalidArgument)
	}

	file, err := createSecretFile(in.OutputFile)
	if err != nil {
		return nil, err
	}

	request := map[string]any{"keyType": keyTypeClient, "scopes": in.Scopes, "tags": nonNil(in.Tags)}
	if in.Description != "" {
		request["description"] = in.Description
	}

	var key v2Key

	err = v2Do(ctx, t, "create oauth client", http.MethodPost, keysPath, request, &key)
	if err == nil && (key.ID == "" || key.Key == "") {
		err = malformed("create oauth client")
	}

	if err != nil {
		file.abandon()

		return nil, err
	}

	if err := file.write(key.Key); err != nil {
		return nil, fmt.Errorf("oauth client %s was created but its secret not saved; revoke it with oauth_client_delete: %w", key.ID, err)
	}

	return map[string]any{"output_file": in.OutputFile, "oauthClient": oauthClientFrom(key)}, nil
}

func oauthClientDelete(ctx context.Context, t *target, in oauthClientDeleteArgs) (any, error) {
	if err := alnumID("client_id", in.ClientID); err != nil {
		return nil, err
	}

	if err := requireConfirm(in.Confirm, in.ClientID, "oauth client id"); err != nil {
		return nil, err
	}

	path := keysPath + "/" + url.PathEscape(in.ClientID)
	if err := v2Do(ctx, t, "delete oauth client", http.MethodDelete, path, nil, nil); err != nil {
		return nil, err
	}

	return map[string]any{"deleted": true, "client_id": in.ClientID}, nil
}

func nodeUpdateClient(ctx context.Context, t *target, in nodeIDArgs) (any, error) {
	if err := numericID("node_id", in.NodeID); err != nil {
		return nil, err
	}

	path := "/api/v2/device/" + url.PathEscape(in.NodeID) + "/update-client"
	if err := v2Do(ctx, t, "update node client", http.MethodPost, path, nil, nil); err != nil {
		return nil, err
	}

	return map[string]any{"updateStarted": true, "node_id": in.NodeID}, nil
}
