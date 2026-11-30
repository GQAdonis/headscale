package pgprovision

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
)

// IdentifierPattern is the only shape a role or database name may take.
// Tenant names are DNS labels of at most 40 characters, so hs_<name> with
// hyphens mapped to underscores always matches.
var IdentifierPattern = regexp.MustCompile(`^hs_[a-z0-9_]{1,40}$`)

// passwordBytes is the entropy of a generated password (spec: at least 32
// bytes).
const passwordBytes = 32

// MinPasswordLength is the length of a generated password: 32 bytes in
// unpadded base64url.
var MinPasswordLength = base64.RawURLEncoding.EncodedLen(passwordBytes)

// passwordPattern accepts only what GeneratePassword emits. Restricting the
// alphabet to ASCII makes SASLprep normalisation the identity, which the
// client-side SCRAM verifier relies on.
var passwordPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// SCRAM-SHA-256 parameters, matching PostgreSQL's defaults.
const (
	scramIterations = 4096
	scramSaltBytes  = 16
)

// Errors for inputs the provisioner refuses before running any SQL.
var (
	ErrInvalidIdentifier = errors.New("invalid postgres identifier")
	ErrInvalidPassword   = errors.New("invalid tenant password")
)

// ValidateIdentifier reports whether name may be used as a role or database
// name.
func ValidateIdentifier(name string) error {
	if !IdentifierPattern.MatchString(name) {
		return fmt.Errorf("%w: %q does not match %s", ErrInvalidIdentifier, name, IdentifierPattern)
	}

	return nil
}

// GeneratePassword returns 32 bytes from crypto/rand as unpadded base64url.
func GeneratePassword() string {
	buf := make([]byte, passwordBytes)
	// crypto/rand.Read never returns an error since Go 1.24; it aborts the
	// program if the system source fails.
	_, _ = rand.Read(buf)

	return base64.RawURLEncoding.EncodeToString(buf)
}

// ValidatePassword reports whether password has the length and alphabet of a
// generated password. It never includes the password in its error.
func ValidatePassword(password string) error {
	if len(password) < MinPasswordLength || !passwordPattern.MatchString(password) {
		return fmt.Errorf("%w: need at least %d base64url characters", ErrInvalidPassword, MinPasswordLength)
	}

	return nil
}

// scramVerifier returns the SCRAM-SHA-256 verifier PostgreSQL stores in
// pg_authid.rolpassword for password, with a random salt. PostgreSQL
// accepts a verifier in CREATE/ALTER ROLE ... PASSWORD and stores it as is.
func scramVerifier(password string) (string, error) {
	salt := make([]byte, scramSaltBytes)
	_, _ = rand.Read(salt)

	return scramVerifierWithSalt(password, salt, scramIterations)
}

// scramVerifierWithSalt implements RFC 5802/7677 key derivation in
// PostgreSQL's storage format:
// SCRAM-SHA-256$<iterations>:<salt>$<StoredKey>:<ServerKey>.
func scramVerifierWithSalt(password string, salt []byte, iterations int) (string, error) {
	salted, err := pbkdf2.Key(sha256.New, password, salt, iterations, sha256.Size)
	if err != nil {
		return "", fmt.Errorf("derive scram salted password: %w", err)
	}

	clientKey := hmacSHA256(salted, "Client Key")
	storedKey := sha256.Sum256(clientKey)
	serverKey := hmacSHA256(salted, "Server Key")

	b64 := base64.StdEncoding.EncodeToString

	return fmt.Sprintf("SCRAM-SHA-256$%d:%s$%s:%s", iterations, b64(salt), b64(storedKey[:]), b64(serverKey)), nil
}

func hmacSHA256(key []byte, msg string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(msg))

	return mac.Sum(nil)
}
