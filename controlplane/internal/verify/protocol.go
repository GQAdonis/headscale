// Package verify answers the shared derper's client-admission requests
// (derper -verify-client-url) by fanning each one out to every Ready
// tenant's headscale POST /verify (OpenSpec change shared-derp-verify-fanout,
// decision 7a).
//
// Wire contract, confirmed against the pinned sources:
//
//   - The derper (tailscale.com/derp/derpserver, Server.verifyClient) POSTs
//     tailcfg.DERPAdmitClientRequest {"NodePublic": "nodekey:<64 hex>",
//     "Source": "<ip>"} with a fixed 5 s timeout. It admits the client only
//     on HTTP 200 with a decodable tailcfg.DERPAdmitClientResponse whose
//     Allow is true. Any other status, an undecodable body or Allow=false
//     rejects the client. -verify-client-url-fail-open only covers transport
//     errors and is set to false in deploy/, so every failure path denies.
//   - headscale (hscontrol/handlers.go, VerifyHandler) accepts only POST,
//     caps the body at 4 KiB (413 above), answers 400 on invalid JSON and
//     otherwise 200 {"Allow": <node key registered in this instance>}.
//
// The JSON shapes are mirrored by small local structs instead of importing
// tailscale.com/tailcfg: the control plane module does not otherwise depend
// on tailscale.com, and the two fields have a stable text encoding
// (key.NodePublic marshals as "nodekey:" plus 64 lowercase hex digits,
// netip.Addr as its string form).
package verify

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"regexp"
)

// MaxBodyBytes caps request and response bodies, matching headscale's
// verifyBodyLimit and the derper's response read limit.
const MaxBodyBytes = 4 << 10

// nodeKeyPrefix is key.NodePublic's text prefix.
const nodeKeyPrefix = "nodekey:"

// logKeyHexChars is how much of a node key's hex appears in logs.
const logKeyHexChars = 8

var nodeKeyPattern = regexp.MustCompile(`^nodekey:[0-9a-f]{64}$`)

// ErrMalformedRequest is returned for bodies that are not a valid admit
// request.
var ErrMalformedRequest = errors.New("verify: malformed admit request")

// admitRequest mirrors tailcfg.DERPAdmitClientRequest.
type admitRequest struct {
	NodePublic string `json:"NodePublic"`
	Source     string `json:"Source"`
}

// Request is a validated admit request.
type Request struct {
	// NodeKey is the node public key in its "nodekey:<hex>" text form.
	NodeKey string
	// Source is the client's address as seen by the derper; it may be
	// invalid (zero) when the derper sent none.
	Source netip.Addr
}

// ParseRequest validates an admit request body. It never echoes the body
// in errors.
func ParseRequest(body []byte) (Request, error) {
	if len(body) == 0 || len(body) > MaxBodyBytes {
		return Request{}, fmt.Errorf("%w: body size %d", ErrMalformedRequest, len(body))
	}

	var raw admitRequest
	if err := json.Unmarshal(body, &raw); err != nil {
		return Request{}, fmt.Errorf("%w: invalid JSON", ErrMalformedRequest)
	}

	if !nodeKeyPattern.MatchString(raw.NodePublic) {
		return Request{}, fmt.Errorf("%w: NodePublic is not a node public key", ErrMalformedRequest)
	}

	req := Request{NodeKey: raw.NodePublic}

	if raw.Source != "" {
		addr, err := netip.ParseAddr(raw.Source)
		if err != nil {
			return Request{}, fmt.Errorf("%w: Source is not an IP address", ErrMalformedRequest)
		}

		req.Source = addr
	}

	return req, nil
}

// body re-encodes the validated request for the tenant calls, so tenants
// only ever see the normalised fields.
func (r Request) body() []byte {
	raw := admitRequest{NodePublic: r.NodeKey}
	if r.Source.IsValid() {
		raw.Source = r.Source.String()
	}

	// Marshalling two strings cannot fail.
	b, _ := json.Marshal(raw)

	return b
}

// KeyPrefix is the loggable form of a node key: the first hex digits only.
func KeyPrefix(nodeKey string) string {
	hex := nodeKey
	if len(hex) > len(nodeKeyPrefix) && hex[:len(nodeKeyPrefix)] == nodeKeyPrefix {
		hex = hex[len(nodeKeyPrefix):]
	}

	if len(hex) > logKeyHexChars {
		hex = hex[:logKeyHexChars]
	}

	return nodeKeyPrefix + hex + "…"
}

// parseResponse decodes a tenant's 200 answer. The Allow key must match
// exactly: encoding/json matches field names case-insensitively, so a body
// such as {"allow":true} would otherwise decode as an admit even though it
// is not the admit-client response headscale emits. Anything that is not
// precisely one {"Allow": <bool>} value is malformed and the caller fails closed.
func parseResponse(body []byte) (bool, error) {
	var fields map[string]json.RawMessage

	dec := json.NewDecoder(bytes.NewReader(body))
	if err := dec.Decode(&fields); err != nil {
		return false, fmt.Errorf("decode tenant response: %w", err)
	}

	// Exactly one JSON value: a second Decode must hit EOF. Trailing data
	// (another object, garbage) is malformed, so the caller fails closed
	// instead of acting on the first value.
	if err := dec.Decode(&json.RawMessage{}); !errors.Is(err, io.EOF) {
		return false, errors.New("tenant response has trailing data after the JSON value")
	}

	raw, ok := fields["Allow"]
	if !ok {
		return false, errors.New("tenant response has no Allow field")
	}

	var allow *bool
	if err := json.Unmarshal(raw, &allow); err != nil {
		return false, fmt.Errorf("decode tenant response Allow: %w", err)
	}

	if allow == nil {
		return false, errors.New("tenant response Allow is null")
	}

	return *allow, nil
}

// encodeResponse is the answer body sent to the derper.
func encodeResponse(allow bool) []byte {
	b, _ := json.Marshal(struct {
		Allow bool `json:"Allow"`
	}{Allow: allow})

	return append(b, '\n')
}
