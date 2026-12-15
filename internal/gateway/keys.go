package gateway

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
)

// Gateway keys look like "mg-<48 hex chars>". The plaintext is shown
// exactly once, at creation; only its SHA-256 hash is stored, so a
// leaked database does not leak usable keys.

// GenerateKey returns a new plaintext gateway key.
func GenerateKey() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "mg-" + hex.EncodeToString(b), nil
}

// HashKey returns the stored form of a plaintext key.
func HashKey(plaintext string) string {
	sum := sha256.Sum256([]byte(plaintext))
	return hex.EncodeToString(sum[:])
}
