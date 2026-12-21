package application

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"strings"
	"time"
)

// TOTP (RFC 6238) implemented with the standard library only: no third-party
// dependency is needed for a 6-digit, 30-second, HMAC-SHA1 code. The Node
// product implements the same algorithm (src/totp.js), so secrets and codes are
// interchangeable across the two backends.

const (
	totpPeriod = 30
	totpDigits = 6
	// totpSkew accepts the previous and next period to tolerate clock drift,
	// matching the Node verifyTotp window of 1.
	totpSkew = 1
)

var base32NoPad = base32.StdEncoding.WithPadding(base32.NoPadding)

// newTOTPSecret generates a 160-bit secret in base32 (RFC 4226 recommends at
// least 128 bits; 20 random bytes is the common authenticator default).
func newTOTPSecret() (string, error) {
	buf := make([]byte, 20)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base32NoPad.EncodeToString(buf), nil
}

// otpauthURL builds the standard otpauth:// URI an authenticator app scans.
func otpauthURL(issuer, account, secret string) string {
	return fmt.Sprintf("otpauth://totp/%s:%s?secret=%s&issuer=%s", issuer, account, secret, issuer)
}

// totpCode computes the 6-digit code for secret at time t.
func totpCode(secret string, t time.Time) (string, error) {
	key, err := base32NoPad.DecodeString(strings.ToUpper(strings.TrimSpace(secret)))
	if err != nil {
		return "", err
	}
	counter := uint64(t.Unix()) / totpPeriod
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], counter)
	mac := hmac.New(sha1.New, key)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	code := (uint32(sum[offset])&0x7f)<<24 | uint32(sum[offset+1])<<16 | uint32(sum[offset+2])<<8 | uint32(sum[offset+3])
	return fmt.Sprintf("%06d", code%1000000), nil
}

// verifyTOTP reports whether code matches secret within the accepted skew.
// Comparison uses constant time to avoid leaking a valid prefix.
func verifyTOTP(secret, code string, now time.Time) bool {
	code = strings.TrimSpace(code)
	if len(code) != totpDigits || secret == "" {
		return false
	}
	for i := -totpSkew; i <= totpSkew; i++ {
		expected, err := totpCode(secret, now.Add(time.Duration(i*totpPeriod)*time.Second))
		if err != nil {
			return false
		}
		if hmac.Equal([]byte(expected), []byte(code)) {
			return true
		}
	}
	return false
}

// TOTPForTest exposes the TOTP computation for transport-level tests. It is not
// used by production code paths.
func TOTPForTest(secret string, t time.Time) (string, error) { return totpCode(secret, t) }
