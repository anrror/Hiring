package application

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/scrypt"
)

// ScryptHasher is the production password hasher: scrypt with a per-password
// random salt and constant-time comparison. The encoded form is
//
//	scrypt$N$r$p$base64(salt)$base64(key)
//
// Parameters are stored with the hash so they can be raised later without
// invalidating existing passwords. SimpleHasher remains only as a test helper
// and is never wired into the production composition root.
type ScryptHasher struct {
	N, R, P int
	KeyLen  int
	SaltLen int
}

// DefaultScryptParams follows current interactive-login guidance: N=2^15,
// r=8, p=1, 32-byte derived key. Memory cost is 32 MiB per hash.
func DefaultScryptParams() ScryptHasher {
	return ScryptHasher{N: 1 << 15, R: 8, P: 1, KeyLen: 32, SaltLen: 16}
}

func (h ScryptHasher) withDefaults() ScryptHasher {
	if h.N <= 0 {
		h.N = 1 << 15
	}
	if h.R <= 0 {
		h.R = 8
	}
	if h.P <= 0 {
		h.P = 1
	}
	if h.KeyLen <= 0 {
		h.KeyLen = 32
	}
	if h.SaltLen <= 0 {
		h.SaltLen = 16
	}
	return h
}

func (h ScryptHasher) HashPassword(password string) (string, error) {
	h = h.withDefaults()
	if len(password) < 8 {
		return "", errors.New("identity: password must be at least 8 characters")
	}
	salt := make([]byte, h.SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("identity: generate salt: %w", err)
	}
	key, err := scrypt.Key([]byte(password), salt, h.N, h.R, h.P, h.KeyLen)
	if err != nil {
		return "", fmt.Errorf("identity: derive key: %w", err)
	}
	return fmt.Sprintf("scrypt$%d$%d$%d$%s$%s", h.N, h.R, h.P,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key)), nil
}

func (h ScryptHasher) VerifyPassword(password, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[0] != "scrypt" {
		return false
	}
	n, err1 := strconv.Atoi(parts[1])
	r, err2 := strconv.Atoi(parts[2])
	p, err3 := strconv.Atoi(parts[3])
	if err1 != nil || err2 != nil || err3 != nil {
		return false
	}
	// Reject absurd parameters to avoid a DoS via a crafted stored hash.
	if n < 2 || n > 1<<20 || r < 1 || r > 64 || p < 1 || p > 16 {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) == 0 || len(salt) > 64 {
		return false
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(want) == 0 || len(want) > 128 {
		return false
	}
	got, err := scrypt.Key([]byte(password), salt, n, r, p, len(want))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1
}

var _ Hasher = ScryptHasher{}
