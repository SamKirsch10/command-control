package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"strings"

	"github.com/samkirsch10/command-control/internal/store"
)

// TokenPrefix starts every API token, so secret scanners can recognize them.
const TokenPrefix = "cmdctl_"

// GeneratedToken is a new API token. Token is shown to the user once; only
// SecretHash is stored.
type GeneratedToken struct {
	ID         string
	Token      string
	SecretHash string
}

// GenerateToken creates a token of the form cmdctl_<id>_<secret>, where <id>
// is the token's ULID (for lookup) and <secret> is 32 random bytes.
func GenerateToken() (GeneratedToken, error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return GeneratedToken{}, err
	}
	s := base64.RawURLEncoding.EncodeToString(secret)
	id := store.NewID()
	return GeneratedToken{ID: id, Token: TokenPrefix + id + "_" + s, SecretHash: HashSecret(s)}, nil
}

// ParseToken splits a token into its ID and secret.
func ParseToken(token string) (id, secret string, ok bool) {
	rest, ok := strings.CutPrefix(token, TokenPrefix)
	if !ok {
		return "", "", false
	}
	id, secret, ok = strings.Cut(rest, "_")
	if !ok || len(id) != 26 || secret == "" {
		return "", "", false
	}
	return id, secret, true
}

// HashSecret hashes a token secret. The secret has 256 bits of entropy, so a
// plain SHA-256 is sufficient (no slow hash needed).
func HashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// SecretMatches compares a secret against a stored hash in constant time.
func SecretMatches(secret, hash string) bool {
	return subtle.ConstantTimeCompare([]byte(HashSecret(secret)), []byte(hash)) == 1
}
