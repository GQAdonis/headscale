package mcpserver

import (
	"context"
	"fmt"
	"strings"
	"time"

	clientv1 "github.com/juanfont/headscale/gen/client/v1"
)

type (
	preAuthKeyCreateArgs struct {
		TargetArg
		User       string   `json:"user,omitempty" jsonschema:"Numeric id of the user who will own nodes registered with the key; may be omitted for a tagged key."`
		Reusable   bool     `json:"reusable,omitempty" jsonschema:"Allow the key to register more than one node."`
		Ephemeral  bool     `json:"ephemeral,omitempty" jsonschema:"Nodes registered with the key are removed when they go offline."`
		Expiration string   `json:"expiration,omitempty" jsonschema:"RFC 3339 expiry time in the future; omitted means one hour from now."`
		Tags       []string `json:"tags,omitempty" jsonschema:"ACL tags (each like tag:server) applied to nodes registered with the key."`
		OutputFile string   `json:"output_file" jsonschema:"Absolute path of a new file to write the key to (created with mode 0600; an existing file is never overwritten)."`
	}
	preAuthKeyExpireArgs struct {
		TargetArg
		ID string `json:"id" jsonschema:"Pre-auth key id from preauthkeys_list."`
	}
	apiKeyCreateArgs struct {
		TargetArg
		Expiration string `json:"expiration,omitempty" jsonschema:"RFC 3339 expiry time in the future; omitted means 90 days from now."`
		OutputFile string `json:"output_file" jsonschema:"Absolute path of a new file to write the key to (created with mode 0600; an existing file is never overwritten)."`
	}
	apiKeyExpireArgs struct {
		TargetArg
		Prefix  string `json:"prefix" jsonschema:"API key prefix as apikeys_list or apikey_create show it (hskey-api-<id>-***), or the bare id."`
		Confirm string `json:"confirm" jsonschema:"The same key's prefix again, in either form; guards against expiring the wrong key (possibly the one this server uses)."`
	}
	policyArgs struct {
		TargetArg
		Policy string `json:"policy" jsonschema:"Complete policy document (HuJSON)."`
	}
)

func registerKeyAndPolicyTools(s *Server) {
	addHeadscaleTool(s, toolSpec{name: "preauthkey_create", mutating: true, description: "Create a pre-auth key for registering nodes, expiring in one hour unless expiration is given; the key is written to output_file, never returned."}, preAuthKeyCreate)
	addHeadscaleTool(s, toolSpec{name: "preauthkey_expire", mutating: true, description: "Expire a pre-auth key by id so it can no longer register nodes."}, preAuthKeyExpire)
	addHeadscaleTool(s, toolSpec{name: "apikey_create", mutating: true, privileged: true, description: "Create an admin API key, expiring in 90 days unless expiration is given; the key is written to output_file, never returned."}, apiKeyCreate)
	addHeadscaleTool(s, toolSpec{name: "apikey_expire", mutating: true, destructive: true, description: "Expire an admin API key by prefix; confirm must equal the prefix."}, apiKeyExpire)
	addHeadscaleTool(s, toolSpec{name: "policy_set", mutating: true, privileged: true, description: "Replace the headscale ACL policy (database policy mode only)."}, policySet)
	addHeadscaleTool(s, toolSpec{name: "policy_check", description: "Validate a policy document against the live users and nodes without applying it."}, policyCheck)
}

func preAuthKeyCreate(ctx context.Context, t *target, in preAuthKeyCreateArgs) (any, error) {
	if in.User != "" {
		if err := numericID("user", in.User); err != nil {
			return nil, err
		}
	}

	expiration, err := expirationOrDefault(in.Expiration, defaultPreAuthKeyExpiry, time.Now())
	if err != nil {
		return nil, err
	}

	file, err := createSecretFile(in.OutputFile)
	if err != nil {
		return nil, err
	}

	key, err := createPreAuthKey(ctx, t, in, expiration)
	if err != nil {
		file.abandon()

		return nil, err
	}

	if err := file.write(key.Key); err != nil {
		return nil, fmt.Errorf("pre-auth key %s was created but not saved; expire it with preauthkey_expire: %w", key.Id, err)
	}

	return map[string]any{"output_file": in.OutputFile, "preAuthKey": preAuthKeyFrom(key)}, nil
}

func createPreAuthKey(ctx context.Context, t *target, in preAuthKeyCreateArgs, expiration time.Time) (clientv1.PreAuthKey, error) {
	const op = "create pre-auth key"

	reusable, ephemeral := in.Reusable, in.Ephemeral
	body := clientv1.CreatePreAuthKeyJSONRequestBody{
		User:       optional(in.User),
		Reusable:   &reusable,
		Ephemeral:  &ephemeral,
		Expiration: &expiration,
	}

	if len(in.Tags) > 0 {
		tags := in.Tags
		body.AclTags = &tags
	}

	resp, err := t.api.V1().CreatePreAuthKeyWithResponse(ctx, body)
	if err != nil {
		return clientv1.PreAuthKey{}, transport(op, err)
	}

	if err := check(op, resp.StatusCode(), resp.ApplicationproblemJSONDefault); err != nil {
		return clientv1.PreAuthKey{}, err
	}

	if resp.JSON200 == nil || resp.JSON200.PreAuthKey.Key == "" {
		return clientv1.PreAuthKey{}, malformed(op)
	}

	return resp.JSON200.PreAuthKey, nil
}

func preAuthKeyExpire(ctx context.Context, t *target, in preAuthKeyExpireArgs) (any, error) {
	const op = "expire pre-auth key"

	if err := numericID("id", in.ID); err != nil {
		return nil, err
	}

	resp, err := t.api.V1().ExpirePreAuthKeyWithResponse(ctx, clientv1.ExpirePreAuthKeyJSONRequestBody{Id: &in.ID})
	if err != nil {
		return nil, transport(op, err)
	}

	if err := check(op, resp.StatusCode(), resp.ApplicationproblemJSONDefault); err != nil {
		return nil, err
	}

	return map[string]any{"expired": true, "id": in.ID}, nil
}

func apiKeyCreate(ctx context.Context, t *target, in apiKeyCreateArgs) (any, error) {
	const op = "create api key"

	expiration, err := expirationOrDefault(in.Expiration, defaultAPIKeyExpiry, time.Now())
	if err != nil {
		return nil, err
	}

	file, err := createSecretFile(in.OutputFile)
	if err != nil {
		return nil, err
	}

	resp, err := t.api.V1().CreateApiKeyWithResponse(ctx, clientv1.CreateApiKeyJSONRequestBody{Expiration: &expiration})
	if err == nil {
		err = check(op, resp.StatusCode(), resp.ApplicationproblemJSONDefault)
	} else {
		err = transport(op, err)
	}

	if err == nil && (resp.JSON200 == nil || resp.JSON200.ApiKey == "") {
		err = malformed(op)
	}

	if err != nil {
		file.abandon()

		return nil, err
	}

	prefix := displayAPIKeyPrefix(apiKeyPrefix(resp.JSON200.ApiKey))

	if err := file.write(resp.JSON200.ApiKey); err != nil {
		return nil, fmt.Errorf("api key %q was created but not saved; expire it with apikey_expire: %w", prefix, err)
	}

	return map[string]any{"output_file": in.OutputFile, "prefix": prefix, "expiration": expiration}, nil
}

// Default lifetimes, as the headscale CLI uses: the server itself stores a
// key without expiration as one that never expires.
const (
	defaultPreAuthKeyExpiry = time.Hour
	defaultAPIKeyExpiry     = 90 * 24 * time.Hour
)

// expirationOrDefault parses an RFC 3339 expiration, or returns now+def
// when value is empty. An expiration that is not in the future is refused.
func expirationOrDefault(value string, def time.Duration, now time.Time) (time.Time, error) {
	if value == "" {
		return now.Add(def).UTC(), nil
	}

	ts, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: expiration must be an RFC 3339 time: %w", ErrInvalidArgument, err)
	}

	if !ts.After(now) {
		return time.Time{}, fmt.Errorf("%w: expiration %s is not in the future", ErrInvalidArgument, value)
	}

	return ts, nil
}

// apiKeyIdentifierLength is the identifier length of hskey-api- keys;
// shorter prefixes are legacy keys.
const apiKeyIdentifierLength = 12

// displayAPIKeyPrefix is the form headscale lists a key prefix in:
// hskey-api-<id>-*** for current keys, <prefix>*** for legacy ones.
func displayAPIKeyPrefix(id string) string {
	if len(id) == apiKeyIdentifierLength {
		return "hskey-api-" + id + "-***"
	}

	return id + "***"
}

// apiKeyID accepts a prefix in the listed form or as the bare id and
// returns the id (letters and digits only).
func apiKeyID(name, value string) (string, error) {
	id := strings.TrimPrefix(value, "hskey-api-")
	id = strings.TrimSuffix(strings.TrimSuffix(id, "-***"), "***")

	if err := alnumID(name, id); err != nil {
		return "", err
	}

	return id, nil
}

// apiKeyPrefix returns the public identifier of an hskey-api-<id>-<secret>
// key, or "" for a key in another format. The secret part is never
// returned.
func apiKeyPrefix(key string) string {
	rest, ok := strings.CutPrefix(key, "hskey-api-")
	if !ok {
		return ""
	}

	id, _, ok := strings.Cut(rest, "-")
	if !ok {
		return ""
	}

	return id
}

func apiKeyExpire(ctx context.Context, t *target, in apiKeyExpireArgs) (any, error) {
	const op = "expire api key"

	id, err := apiKeyID("prefix", in.Prefix)
	if err != nil {
		return nil, err
	}

	// confirm may use either form of the same key; anything else, including
	// a malformed confirm, is a mismatch.
	confirmed, cerr := apiKeyID("confirm", in.Confirm)
	if cerr != nil || confirmed != id {
		return nil, requireConfirm("", displayAPIKeyPrefix(id), "api key prefix (either form)")
	}

	resp, err := t.api.V1().ExpireApiKeyWithResponse(ctx, clientv1.ExpireApiKeyJSONRequestBody{Prefix: &id})
	if err != nil {
		return nil, transport(op, err)
	}

	if err := check(op, resp.StatusCode(), resp.ApplicationproblemJSONDefault); err != nil {
		return nil, err
	}

	return map[string]any{"expired": true, "prefix": displayAPIKeyPrefix(id)}, nil
}

func policySet(ctx context.Context, t *target, in policyArgs) (any, error) {
	const op = "set policy"

	if err := required("policy", in.Policy); err != nil {
		return nil, err
	}

	resp, err := t.api.V1().SetPolicyWithResponse(ctx, clientv1.SetPolicyJSONRequestBody{Policy: &in.Policy})
	if err != nil {
		return nil, transport(op, err)
	}

	if err := check(op, resp.StatusCode(), resp.ApplicationproblemJSONDefault); err != nil {
		return nil, err
	}

	if resp.JSON200 == nil {
		return nil, malformed(op)
	}

	return map[string]any{"applied": true, "updatedAt": resp.JSON200.UpdatedAt}, nil
}

func policyCheck(ctx context.Context, t *target, in policyArgs) (any, error) {
	const op = "check policy"

	if err := required("policy", in.Policy); err != nil {
		return nil, err
	}

	resp, err := t.api.V1().CheckPolicyWithResponse(ctx, clientv1.CheckPolicyJSONRequestBody{Policy: &in.Policy})
	if err != nil {
		return nil, transport(op, err)
	}

	if err := check(op, resp.StatusCode(), resp.ApplicationproblemJSONDefault); err != nil {
		return nil, err
	}

	return map[string]any{"valid": true}, nil
}
