// Package credential generates and hashes generic OpenAPI credentials. Only
// the SHA-256 hash is stored; plaintext is returned once on issue/rotation.
package credential

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"strings"
)

const (
	Prefix     = "aim_oa_"
	rawByteLen = 32
)

var ErrInvalidFormat = errors.New("invalid openapi credential format")

func Generate() (string, error) {
	buf := make([]byte, rawByteLen)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return Prefix + hex.EncodeToString(buf), nil
}

func Hash(plaintext string) string {
	sum := sha256.Sum256([]byte(plaintext))
	return hex.EncodeToString(sum[:])
}

func VerifyHash(plaintext, expectedHex string) bool {
	got := Hash(plaintext)
	return subtle.ConstantTimeCompare([]byte(got), []byte(expectedHex)) == 1
}

func ParsePlaintext(s string) (string, error) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, Prefix) {
		return "", ErrInvalidFormat
	}
	rest := strings.TrimPrefix(s, Prefix)
	if len(rest) != rawByteLen*2 {
		return "", ErrInvalidFormat
	}
	if _, err := hex.DecodeString(rest); err != nil {
		return "", ErrInvalidFormat
	}
	return s, nil
}

func GenerateWebhookSecret() (string, error) {
	buf := make([]byte, rawByteLen)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}
