// Package idgen generates server-side, non-guessable identifiers. IDs are
// opaque strings with a stable prefix so that logs and operators can tell types
// apart without leaking sequence information.
package idgen

import (
	"crypto/rand"
	"encoding/hex"
)

// New returns prefix + "_" + 24 hex characters (96 bits of entropy).
func New(prefix string) string {
	var buf [12]byte
	if _, err := rand.Read(buf[:]); err != nil {
		// The OS entropy source is required for correctness. Fail closed
		// instead of emitting a predictable identifier.
		panic("idgen: entropy source unavailable: " + err.Error())
	}
	return prefix + "_" + hex.EncodeToString(buf[:])
}
