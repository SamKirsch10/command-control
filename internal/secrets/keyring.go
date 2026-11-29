// Package secrets implements the built-in secret store (D-008, SEC-S1/S2):
// envelope encryption with AES-256-GCM. Every value gets a random data key
// (DEK); the DEK is wrapped by the master key (KEK). Ciphertexts are bound to
// the record they belong to (associated data), so they can't be swapped
// between rows. Old master keys stay usable for decryption, which makes key
// rotation a matter of adding a key and rewrapping.
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

const keySize = 32

// Key is a master key.
type Key struct {
	// ID identifies the key inside sealed values without revealing it.
	ID  string
	raw []byte
}

// ParseKey decodes a base64-encoded 32-byte master key.
func ParseKey(s string) (Key, error) {
	s = strings.TrimSpace(s)
	raw, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		if raw, err = base64.RawURLEncoding.DecodeString(s); err != nil {
			return Key{}, errors.New("master key must be base64")
		}
	}
	if len(raw) != keySize {
		return Key{}, fmt.Errorf("master key must decode to %d bytes, got %d", keySize, len(raw))
	}
	sum := sha256.Sum256(append([]byte("command-control master key id\x00"), raw...))
	return Key{ID: hex.EncodeToString(sum[:4]), raw: raw}, nil
}

// GenerateKey returns a new random master key, base64-encoded.
func GenerateKey() (string, error) {
	raw := make([]byte, keySize)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(raw), nil
}

// Keyring seals with the current master key and opens with any known key.
type Keyring struct {
	current Key
	keys    map[string]Key
}

// NewKeyring creates a keyring. previous keys are only used for decryption.
func NewKeyring(current Key, previous ...Key) *Keyring {
	k := &Keyring{current: current, keys: map[string]Key{current.ID: current}}
	for _, p := range previous {
		if _, dup := k.keys[p.ID]; !dup {
			k.keys[p.ID] = p
		}
	}
	return k
}

// CurrentKeyID is the ID of the key new values are sealed with.
func (k *Keyring) CurrentKeyID() string { return k.current.ID }

// ErrDecrypt means a sealed value could not be opened: it is corrupt, bound
// to a different record, or sealed with a master key that isn't configured.
var ErrDecrypt = errors.New("cannot decrypt secret")

const sealVersion = "v1"

// Seal encrypts plaintext for the record identified by aad. The result is
// "v1.<key id>.<wrapped DEK>.<ciphertext>", with binary parts in base64url.
func (k *Keyring) Seal(plaintext []byte, aad string) (string, error) {
	dek := make([]byte, keySize)
	if _, err := rand.Read(dek); err != nil {
		return "", err
	}
	wrapped, err := gcmSeal(k.current.raw, dek, []byte("dek\x00"+aad))
	if err != nil {
		return "", err
	}
	ct, err := gcmSeal(dek, plaintext, []byte("data\x00"+aad))
	if err != nil {
		return "", err
	}
	b64 := base64.RawURLEncoding
	return strings.Join([]string{sealVersion, k.current.ID, b64.EncodeToString(wrapped), b64.EncodeToString(ct)}, "."), nil
}

// Open decrypts a value produced by Seal for the same aad.
func (k *Keyring) Open(sealed, aad string) ([]byte, error) {
	parts := strings.Split(sealed, ".")
	if len(parts) != 4 || parts[0] != sealVersion {
		return nil, fmt.Errorf("%w: malformed value", ErrDecrypt)
	}
	key, ok := k.keys[parts[1]]
	if !ok {
		return nil, fmt.Errorf("%w: sealed with unknown master key %s", ErrDecrypt, parts[1])
	}
	b64 := base64.RawURLEncoding
	wrapped, err1 := b64.DecodeString(parts[2])
	ct, err2 := b64.DecodeString(parts[3])
	if err1 != nil || err2 != nil {
		return nil, fmt.Errorf("%w: malformed value", ErrDecrypt)
	}
	dek, err := gcmOpen(key.raw, wrapped, []byte("dek\x00"+aad))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecrypt, err)
	}
	pt, err := gcmOpen(dek, ct, []byte("data\x00"+aad))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecrypt, err)
	}
	return pt, nil
}

// KeyID returns the master key ID a sealed value was sealed with.
func KeyID(sealed string) string {
	parts := strings.Split(sealed, ".")
	if len(parts) != 4 {
		return ""
	}
	return parts[1]
}

// IsSealed reports whether s looks like a value produced by Seal.
func IsSealed(s string) bool {
	return strings.HasPrefix(s, sealVersion+".") && strings.Count(s, ".") == 3
}

// Rewrap re-seals a value with the current master key. Values already sealed
// with it are returned unchanged.
func (k *Keyring) Rewrap(sealed, aad string) (string, bool, error) {
	if KeyID(sealed) == k.current.ID {
		return sealed, false, nil
	}
	pt, err := k.Open(sealed, aad)
	if err != nil {
		return "", false, err
	}
	out, err := k.Seal(pt, aad)
	return out, err == nil, err
}

// gcmSeal returns nonce || ciphertext.
func gcmSeal(key, plaintext, aad []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, plaintext, aad), nil
}

func gcmOpen(key, sealed, aad []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(sealed) < gcm.NonceSize() {
		return nil, errors.New("ciphertext too short")
	}
	nonce, ct := sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():]
	return gcm.Open(nil, nonce, ct, aad)
}

// EphemeralKeyring returns a keyring with a random, unsaved master key. It is
// meant for tests: values sealed with it can't be opened after the process ends.
func EphemeralKeyring() *Keyring {
	s, err := GenerateKey()
	if err != nil {
		panic(err)
	}
	k, err := ParseKey(s)
	if err != nil {
		panic(err)
	}
	return NewKeyring(k)
}
