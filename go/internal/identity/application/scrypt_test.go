package application

import (
	"context"
	"strings"
	"testing"
	"time"

	memory "github.com/anrror/Hiring/go/internal/identity/adapters/memory"
	"github.com/anrror/Hiring/go/internal/platform/clock"
)

func fastHasher() ScryptHasher {
	return ScryptHasher{N: 1 << 10, R: 8, P: 1, KeyLen: 32, SaltLen: 16}
}

func TestScryptHashAndVerify(t *testing.T) {
	h := fastHasher()
	enc, err := h.HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(enc, "scrypt$") {
		t.Fatalf("unexpected encoding: %s", enc)
	}
	if !h.VerifyPassword("correct horse battery staple", enc) {
		t.Fatal("correct password rejected")
	}
	if h.VerifyPassword("correct horse battery stapl", enc) {
		t.Fatal("wrong password accepted")
	}
	// Same password must hash differently each time (random salt).
	enc2, err := h.HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if enc == enc2 {
		t.Fatal("hashes are not salted")
	}
}

func TestScryptRejectsShortPasswordAndMalformedHashes(t *testing.T) {
	h := fastHasher()
	if _, err := h.HashPassword("short"); err == nil {
		t.Fatal("short password must be rejected")
	}
	for _, bad := range []string{
		"", "dev$abc", "scrypt$1$2", "scrypt$x$8$1$c2FsdA$a2V5",
		"scrypt$1048577$8$1$c2FsdA$a2V5", "scrypt$1024$8$1$!!!$a2V5",
	} {
		if h.VerifyPassword("password123", bad) {
			t.Fatalf("malformed hash accepted: %q", bad)
		}
	}
}

// TestScryptHasherSatisfiesServiceFlow exercises login with the production
// hasher through the application service (in-memory store).
func TestScryptHasherSatisfiesServiceFlow(t *testing.T) {
	svc := NewService(memory.NewStore(), fastHasher(), clock.Fixed{T: time.Unix(1000, 0)})
	ctx := context.Background()
	if _, err := svc.BootstrapTenant(ctx, BootstrapRequest{TenantID: "tnt_a", Email: "scrypt-admin@example.com", Name: "Admin", Password: "secret123"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Login(ctx, "scrypt-admin@example.com", "secret123", "tnt_a"); err != nil {
		t.Fatalf("login with scrypt hasher: %v", err)
	}
	if _, err := svc.Login(ctx, "scrypt-admin@example.com", "secret124", "tnt_a"); err == nil {
		t.Fatal("wrong password accepted")
	}
}
