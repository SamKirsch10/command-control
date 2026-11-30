package pki

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"strings"

	"github.com/samkirsch10/command-control/internal/auth"
	"github.com/samkirsch10/command-control/internal/store"
)

// JoinTokenPrefix starts every join token, so secret scanners can find them.
const JoinTokenPrefix = "cmdctljoin_"

// GeneratedJoinToken is a new join token. Token is shown once; only
// SecretHash is stored.
type GeneratedJoinToken struct {
	ID         string
	Token      string
	SecretHash string
}

// GenerateJoinToken creates cmdctljoin_<id>_<ca-sha256>_<secret>: the
// token's ULID for lookup, the CA fingerprint the worker pins when it
// first connects, and 32 random bytes (D-040).
func GenerateJoinToken(caFingerprint string) (GeneratedJoinToken, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return GeneratedJoinToken{}, err
	}
	secret := base64.RawURLEncoding.EncodeToString(b)
	id := store.NewID()
	return GeneratedJoinToken{
		ID: id, Token: JoinTokenPrefix + id + "_" + caFingerprint + "_" + secret, SecretHash: auth.HashSecret(secret),
	}, nil
}

// ParseJoinToken splits a join token. The secret may contain "_", so the
// fixed-length ID and fingerprint are cut off first.
func ParseJoinToken(token string) (id, caFingerprint, secret string, ok bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(token), JoinTokenPrefix)
	if !ok || len(rest) < 26+1+64+2 || rest[26] != '_' || rest[26+1+64] != '_' {
		return "", "", "", false
	}
	id, caFingerprint, secret = rest[:26], rest[27:27+64], rest[27+64+1:]
	if _, err := hex.DecodeString(caFingerprint); err != nil {
		return "", "", "", false
	}
	return id, caFingerprint, secret, true
}
