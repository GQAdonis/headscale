package pgprovision

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateIdentifier(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		isValid bool
	}{
		{name: "simple", input: "hs_alpha", isValid: true},
		{name: "mapped hyphens", input: "hs_team_a", isValid: true},
		{name: "longest tenant name", input: "hs_" + strings.Repeat("a", 40), isValid: true},
		{name: "too long", input: "hs_" + strings.Repeat("a", 41)},
		{name: "missing prefix", input: "alpha"},
		{name: "prefix only", input: "hs_"},
		{name: "uppercase", input: "hs_Alpha"},
		{name: "hyphen", input: "hs_team-a"},
		{name: "double quote", input: `hs_a"b`},
		{name: "single quote", input: "hs_a'b"},
		{name: "semicolon", input: "hs_a;DROP DATABASE postgres"},
		{name: "space", input: "hs_a b"},
		{name: "newline", input: "hs_a\n"},
		{name: "empty", input: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateIdentifier(tt.input)
			if tt.isValid {
				require.NoError(t, err)

				return
			}

			require.ErrorIs(t, err, ErrInvalidIdentifier)
		})
	}
}

func TestGeneratePassword(t *testing.T) {
	seen := map[string]bool{}

	for range 64 {
		p := GeneratePassword()
		require.Len(t, p, MinPasswordLength)
		require.NoError(t, ValidatePassword(p))

		raw, err := base64.RawURLEncoding.DecodeString(p)
		require.NoError(t, err)
		require.Len(t, raw, 32, "spec: at least 32 bytes of entropy")

		require.False(t, seen[p], "generated passwords must not repeat")
		seen[p] = true
	}
}

func TestValidatePasswordNeverEchoesInput(t *testing.T) {
	for _, p := range []string{"", "short", strings.Repeat("a", MinPasswordLength-1), strings.Repeat("é", MinPasswordLength), strings.Repeat("a'", MinPasswordLength)} {
		err := ValidatePassword(p)
		require.ErrorIs(t, err, ErrInvalidPassword)

		if p != "" {
			require.NotContains(t, err.Error(), p)
		}
	}
}

// TestScramVerifierMatchesRFC7677 checks the derivation against the
// SCRAM-SHA-256 example exchange in RFC 7677 section 3 (user "user",
// password "pencil"): the server signature and the client proof computed
// from our StoredKey/ServerKey must match the RFC's.
func TestScramVerifierMatchesRFC7677(t *testing.T) {
	salt, err := base64.StdEncoding.DecodeString("W22ZaJ0SNY7soEsUEjb6gQ==")
	require.NoError(t, err)

	verifier, err := scramVerifierWithSalt("pencil", salt, 4096)
	require.NoError(t, err)

	assert.Equal(t,
		"SCRAM-SHA-256$4096:W22ZaJ0SNY7soEsUEjb6gQ==$WG5d8oPm3OtcPnkdi4Uo7BkeZkBFzpcXkuLmtbsT4qY=:wfPLwcE6nTWhTAmQ7tl2KeoiWGPlZqQxSrmfPwDl2dU=",
		verifier)

	storedKey, serverKey := parseVerifier(t, verifier)

	authMessage := "n=user,r=rOprNGfwEbeRWgbNEkqO," +
		"r=rOprNGfwEbeRWgbNEkqO%hvYDpWUa2RaTCAfuxFIlj)hNlF$k0,s=W22ZaJ0SNY7soEsUEjb6gQ==,i=4096," +
		"c=biws,r=rOprNGfwEbeRWgbNEkqO%hvYDpWUa2RaTCAfuxFIlj)hNlF$k0"

	serverSignature := hmacSHA256(serverKey, authMessage)
	assert.Equal(t, "6rriTRBi23WpRR/wtup+mMhUZUn/dB5nLTJRsjl95G4=", base64.StdEncoding.EncodeToString(serverSignature))

	// The server verifies a proof by recovering ClientKey and hashing it.
	proof, err := base64.StdEncoding.DecodeString("dHzbZapWIk4jUhN+Ute9ytag9zjfMHgsqmmiz7AndVQ=")
	require.NoError(t, err)

	clientSignature := hmacSHA256(storedKey, authMessage)
	clientKey := make([]byte, len(proof))

	for i := range proof {
		clientKey[i] = proof[i] ^ clientSignature[i]
	}

	recovered := sha256.Sum256(clientKey)
	assert.True(t, hmac.Equal(storedKey, recovered[:]), "client proof must verify against StoredKey")
}

func TestScramVerifierUsesFreshSalt(t *testing.T) {
	a, err := scramVerifier("pencil")
	require.NoError(t, err)
	b, err := scramVerifier("pencil")
	require.NoError(t, err)

	require.NotEqual(t, a, b)
	require.True(t, strings.HasPrefix(a, "SCRAM-SHA-256$"+strconv.Itoa(scramIterations)+":"))
	require.NotContains(t, a, "pencil")
}

func parseVerifier(t *testing.T, verifier string) (storedKey, serverKey []byte) {
	t.Helper()

	parts := strings.Split(verifier, "$")
	require.Len(t, parts, 3)

	keys := strings.Split(parts[2], ":")
	require.Len(t, keys, 2)

	storedKey, err := base64.StdEncoding.DecodeString(keys[0])
	require.NoError(t, err)

	serverKey, err = base64.StdEncoding.DecodeString(keys[1])
	require.NoError(t, err)

	return storedKey, serverKey
}

func TestScrubbedWithholdsCredentials(t *testing.T) {
	secret := GeneratePassword()

	clean := scrubbed("op", errors.New("connection refused"), secret)
	require.EqualError(t, clean, "op: connection refused")

	dirty := scrubbed("op", errors.New("bad value "+secret), secret)
	require.ErrorIs(t, dirty, errCredentialInError)
	require.NotContains(t, dirty.Error(), secret)
	require.Nil(t, errors.Unwrap(errors.Unwrap(dirty)), "the original error must not stay reachable")
}
