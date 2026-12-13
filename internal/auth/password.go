// Package auth implements authentication (local passwords, API tokens, signed
// session cookies) and the RBAC permission matrix (sdd/security.md, D-041).
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

// Password length limits. The upper bound keeps hashing cost predictable.
const (
	MinPasswordLength = 12
	MaxPasswordLength = 256
)

// hashParams are argon2id parameters (SEC-A1). The defaults follow OWASP's
// recommendation of 19 MiB memory and 2 iterations.
type hashParams struct {
	memoryKiB uint32
	time      uint32
	threads   uint8
	saltLen   int
	keyLen    uint32
}

var params = hashParams{memoryKiB: 19 * 1024, time: 2, threads: 1, saltLen: 16, keyLen: 32}

// hashSlots bounds concurrent hashing, so a burst of logins can't use more
// than len(hashSlots) * memoryKiB of memory.
var hashSlots = make(chan struct{}, 4)

// UseFastHashingForTests lowers the argon2id cost. Only tests may call it.
func UseFastHashingForTests() {
	params = hashParams{memoryKiB: 64, time: 1, threads: 1, saltLen: 16, keyLen: 32}
}

// ValidatePassword checks password policy.
func ValidatePassword(pw string) error {
	n := utf8.RuneCountInString(pw)
	if n < MinPasswordLength {
		return fmt.Errorf("password must be at least %d characters", MinPasswordLength)
	}
	if n > MaxPasswordLength {
		return fmt.Errorf("password must be at most %d characters", MaxPasswordLength)
	}
	return nil
}

// HashPassword returns an argon2id hash in PHC string format.
func HashPassword(pw string) (string, error) {
	salt := make([]byte, params.saltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := derive(pw, salt, params)
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, params.memoryKiB, params.time, params.threads, b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

// VerifyPassword reports whether pw matches hash, using the parameters stored
// in the hash. An empty hash never matches.
func VerifyPassword(hash, pw string) (bool, error) {
	if hash == "" || len(pw) > MaxPasswordLength*4 || utf8.RuneCountInString(pw) > MaxPasswordLength {
		return false, nil
	}
	p, salt, key, err := parseHash(hash)
	if err != nil {
		return false, err
	}
	got := derive(pw, salt, p)
	return subtle.ConstantTimeCompare(got, key) == 1, nil
}

func derive(pw string, salt []byte, p hashParams) []byte {
	hashSlots <- struct{}{}
	defer func() { <-hashSlots }()
	return argon2.IDKey([]byte(pw), salt, p.time, p.memoryKiB, p.threads, p.keyLen)
}

var errBadHash = errors.New("malformed password hash")

func parseHash(hash string) (hashParams, []byte, []byte, error) {
	parts := strings.Split(hash, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return hashParams{}, nil, nil, errBadHash
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return hashParams{}, nil, nil, errBadHash
	}
	var p hashParams
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &p.memoryKiB, &p.time, &p.threads); err != nil {
		return hashParams{}, nil, nil, errBadHash
	}
	b64 := base64.RawStdEncoding
	salt, err := b64.DecodeString(parts[4])
	if err != nil {
		return hashParams{}, nil, nil, errBadHash
	}
	key, err := b64.DecodeString(parts[5])
	if err != nil || len(key) == 0 {
		return hashParams{}, nil, nil, errBadHash
	}
	p.keyLen = uint32(len(key))
	return p, salt, key, nil
}

// GeneratePassword returns a random password of n characters from an
// unambiguous alphabet (no 0/O, 1/l/I).
func GeneratePassword(n int) (string, error) {
	const alphabet = "abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	out := make([]byte, n)
	for i, b := range buf {
		// 256 % 57 != 0 gives a slight bias; irrelevant for a 24-char password.
		out[i] = alphabet[int(b)%len(alphabet)]
	}
	return string(out), nil
}
