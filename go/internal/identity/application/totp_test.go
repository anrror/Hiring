package application

import (
	"testing"
	"time"
)

// TestTOTPMatchesRFC6238Vector checks the implementation against the RFC 6238
// SHA-1 test vector (secret "12345678901234567890", T=59 -> 94287082 for 8
// digits; the 6-digit code is its lower six digits 287082).
func TestTOTPMatchesRFC6238Vector(t *testing.T) {
	// base32 of "12345678901234567890"
	secret := "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	code, err := totpCode(secret, time.Unix(59, 0))
	if err != nil {
		t.Fatal(err)
	}
	if code != "287082" {
		t.Fatalf("TOTP at T=59 = %s, want 287082", code)
	}
	// Another RFC vector: T=1111111109 -> 081804 (6-digit tail of 07081804).
	code, err = totpCode(secret, time.Unix(1111111109, 0))
	if err != nil {
		t.Fatal(err)
	}
	if code != "081804" {
		t.Fatalf("TOTP at T=1111111109 = %s, want 081804", code)
	}
}

func TestVerifyTOTPWindow(t *testing.T) {
	secret, err := newTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_700_000_000, 0)
	code, _ := totpCode(secret, now)
	if !verifyTOTP(secret, code, now) {
		t.Fatal("current code rejected")
	}
	// One period of clock drift is accepted in either direction.
	if !verifyTOTP(secret, code, now.Add(30*time.Second)) {
		t.Fatal("previous-period code rejected (skew -1)")
	}
	if !verifyTOTP(secret, code, now.Add(-30*time.Second)) {
		t.Fatal("next-period code rejected (skew +1)")
	}
	// Two periods away is rejected.
	if verifyTOTP(secret, code, now.Add(90*time.Second)) {
		t.Fatal("code accepted outside the skew window")
	}
	// Malformed and wrong codes are rejected, as is an empty secret.
	if verifyTOTP(secret, "000000", now) && code != "000000" {
		t.Fatal("wrong code accepted")
	}
	if verifyTOTP(secret, code[:5], now) || verifyTOTP(secret, "abcdef", now) || verifyTOTP("", code, now) {
		t.Fatal("malformed input accepted")
	}
}

func TestNewTOTPSecretIsUniqueAndBase32(t *testing.T) {
	a, err := newTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	b, err := newTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	if a == b || len(a) != 32 {
		t.Fatalf("secrets a=%q b=%q", a, b)
	}
	for _, ch := range a {
		if !(ch >= 'A' && ch <= 'Z') && !(ch >= '2' && ch <= '7') {
			t.Fatalf("secret has non-base32 char %q", ch)
		}
	}
}
