package domain

import (
	"errors"
	"testing"
	"time"
)

var t0 = time.Unix(1000, 0)

func TestNewUserValidation(t *testing.T) {
	if _, err := NewUser("not-an-email", "A", "hash", t0); !errors.Is(err, ErrInvalidEmail) {
		t.Fatalf("err = %v, want ErrInvalidEmail", err)
	}
	if _, err := NewUser("a@b.com", "", "hash", t0); err == nil {
		t.Fatal("expected empty name to fail")
	}
	if _, err := NewUser("a@b.com", "A", "", t0); err == nil {
		t.Fatal("expected empty hash to fail")
	}
	u, err := NewUser(" A@B.com ", "Alice", "hash", t0)
	if err != nil {
		t.Fatal(err)
	}
	if u.Email() != "a@b.com" {
		t.Fatalf("email = %q", u.Email())
	}
	if !u.Active() {
		t.Fatal("new user must be active")
	}
}

func TestUserMFA(t *testing.T) {
	u, _ := NewUser("a@b.com", "A", "hash", t0)
	if err := u.EnableMFA("short", t0); err == nil {
		t.Fatal("expected short secret to fail")
	}
	if err := u.EnableMFA("0123456789abcdef", t0); err != nil {
		t.Fatal(err)
	}
	if !u.MFAEnabled() {
		t.Fatal("mfa should be enabled")
	}
	if err := u.DisableMFA(t0); err != nil {
		t.Fatal(err)
	}
	if u.MFAEnabled() {
		t.Fatal("mfa should be disabled")
	}
	if err := u.DisableMFA(t0); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("err = %v", err)
	}
}

func TestMembershipRoleAndDeactivate(t *testing.T) {
	m, err := NewMembership("tnt_a", "usr_1", RoleInterviewer, t0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewMembership("tnt_a", "usr_1", Role("owner"), t0); !errors.Is(err, ErrInvalidRole) {
		t.Fatalf("err = %v, want ErrInvalidRole", err)
	}
	if err := m.ChangeRole(RoleRecruiter, t0); err != nil {
		t.Fatal(err)
	}
	if m.Role() != RoleRecruiter {
		t.Fatalf("role = %s", m.Role())
	}
	if err := m.Deactivate(t0); err != nil {
		t.Fatal(err)
	}
	if m.Active() {
		t.Fatal("membership should be inactive")
	}
	if err := m.Deactivate(t0); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("err = %v", err)
	}
}

func TestAPIKeyLifecycle(t *testing.T) {
	exp := t0.Add(24 * time.Hour)
	k, err := NewAPIKey("tnt_a", "CI", "ios_abc", "hash", "usr_1", []string{"jobs:read"}, &exp, t0)
	if err != nil {
		t.Fatal(err)
	}
	if !k.HasScope("jobs:read") || k.HasScope("jobs:write") {
		t.Fatal("scope check wrong")
	}
	if err := k.Usable(t0); err != nil {
		t.Fatalf("expected usable: %v", err)
	}
	if err := k.Usable(exp.Add(time.Second)); !errors.Is(err, ErrKeyExpired) {
		t.Fatalf("err = %v, want ErrKeyExpired", err)
	}
	k.Revoke(t0)
	if !k.Revoked() {
		t.Fatal("expected revoked")
	}
	if err := k.Usable(t0); !errors.Is(err, ErrKeyExpired) {
		t.Fatalf("err = %v, want ErrKeyExpired", err)
	}
}

func TestAPIKeyValidation(t *testing.T) {
	if _, err := NewAPIKey("tnt_a", "CI", "p", "h", "u", nil, nil, t0); err == nil {
		t.Fatal("expected empty scopes to fail")
	}
	past := t0.Add(-time.Hour)
	if _, err := NewAPIKey("tnt_a", "CI", "p", "h", "u", []string{"a"}, &past, t0); err == nil {
		t.Fatal("expected past expiry to fail")
	}
}

func TestAuthSessionValidity(t *testing.T) {
	s, err := NewAuthSession("u1", "tnt_a", "hash", t0.Add(time.Hour), t0)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Valid(t0) {
		t.Fatal("should be valid")
	}
	if s.Valid(t0.Add(2 * time.Hour)) {
		t.Fatal("should be expired")
	}
	s.Revoke(t0)
	if s.Valid(t0) {
		t.Fatal("revoked session must be invalid")
	}
}
