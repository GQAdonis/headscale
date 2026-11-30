package verify

import (
	"encoding/json"
	"net/netip"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The derper sends tailcfg.DERPAdmitClientRequest, whose NodePublic is
// key.NodePublic's text form and Source a netip.Addr. This is a request as
// the pinned derper encodes it.
func TestParseRequestDerperShape(t *testing.T) {
	body := `{"NodePublic":"` + testKey(40) + `","Source":"fd7a:115c:a1e0::1"}`

	req, err := ParseRequest([]byte(body))
	require.NoError(t, err)
	require.Equal(t, testKey(40), req.NodeKey)
	require.Equal(t, netip.MustParseAddr("fd7a:115c:a1e0::1"), req.Source)
}

func TestParseRequestWithoutSource(t *testing.T) {
	req, err := ParseRequest([]byte(`{"NodePublic":"` + testKey(41) + `"}`))
	require.NoError(t, err)
	require.False(t, req.Source.IsValid())

	var round admitRequest
	require.NoError(t, json.Unmarshal(req.body(), &round))
	require.Equal(t, admitRequest{NodePublic: testKey(41)}, round)
}

func TestParseRequestErrorsDoNotEchoInput(t *testing.T) {
	secret := "nodekey:" + strings.Repeat("f", 63) + "Z"

	_, err := ParseRequest([]byte(`{"NodePublic":"` + secret + `"}`))
	require.ErrorIs(t, err, ErrMalformedRequest)
	require.NotContains(t, err.Error(), secret)
}

func TestKeyPrefixHidesKey(t *testing.T) {
	key := testKey(42)
	p := KeyPrefix(key)

	require.True(t, strings.HasPrefix(p, "nodekey:"))
	require.NotContains(t, p, key[len("nodekey:"):len("nodekey:")+logKeyHexChars+1])
	require.Less(t, len(p), len(key))
}

func TestParseResponse(t *testing.T) {
	for body, want := range map[string]bool{`{"Allow":true}` + "\n": true, `{"Allow":false}`: false} {
		got, err := parseResponse([]byte(body))
		require.NoError(t, err)
		require.Equal(t, want, got)
	}

	for _, body := range []string{`{}`, `{"allow":true}`, `[]`, ``} {
		_, err := parseResponse([]byte(body))
		require.Error(t, err, "body %q", body)
	}
}

// A tenant response must be exactly one JSON value: trailing data, even a
// second well-formed object, is malformed and fails closed rather than the
// first value being used.
func TestParseResponse_RejectsTrailingData(t *testing.T) {
	for _, body := range []string{
		`{"Allow":true}{"Allow":false}`,
		`{"Allow":true} x`,
		`{"Allow":true}` + "\n" + `{"Allow":true}`,
		`{"Allow":true}]`,
	} {
		_, err := parseResponse([]byte(body))
		require.Error(t, err, "body %q", body)
	}

	// Trailing whitespace after the single value is still fine.
	got, err := parseResponse([]byte(`{"Allow":true}` + " \n\t"))
	require.NoError(t, err)
	require.True(t, got)
}
