package tenant

import (
	"errors"
	"testing"
)

func TestNewTenant(t *testing.T) {
	tn, err := NewTenant("tnt_a", "Acme", "Acme Inc", "cn-east", TierPooled, "t0")
	if err != nil {
		t.Fatal(err)
	}
	if tn.Status() != StatusActive || !tn.CanServe() {
		t.Fatalf("new tenant must be active: %s", tn.Status())
	}
	if tn.Slug() != "acme" {
		t.Fatalf("slug = %q", tn.Slug())
	}
}

func TestTenantSlugValidation(t *testing.T) {
	for _, slug := range []string{"", "a", "-abc", "abc-", "a b", "a_b"} {
		if _, err := NewTenant("tnt_a", slug, "N", "cn-east", TierPooled, "t0"); !errors.Is(err, ErrSlugInvalid) {
			t.Fatalf("slug %q: err = %v, want ErrSlugInvalid", slug, err)
		}
	}
	if _, err := NewTenant("tnt_a", "acme-01", "N", "cn-east", TierPooled, "t0"); err != nil {
		t.Fatalf("valid slug rejected: %v", err)
	}
	// Uppercase input is normalized, not rejected.
	if tn, err := NewTenant("tnt_a", "Acme", "N", "cn-east", TierPooled, "t0"); err != nil || tn.Slug() != "acme" {
		t.Fatalf("uppercase slug: tn=%v err=%v", tn, err)
	}
}

func TestTenantStatusTransitions(t *testing.T) {
	tn, _ := NewTenant("tnt_a", "acme", "Acme", "cn-east", TierPooled, "t0")
	if err := tn.Suspend(); err != nil {
		t.Fatal(err)
	}
	if tn.CanServe() {
		t.Fatal("suspended tenant must not serve")
	}
	if err := tn.Suspend(); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("double suspend err = %v", err)
	}
	if err := tn.Reactivate(); err != nil {
		t.Fatal(err)
	}
	if !tn.CanServe() {
		t.Fatal("reactivated tenant must serve")
	}
	if err := tn.Close(); err != nil {
		t.Fatal(err)
	}
	if err := tn.Reactivate(); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("reopen closed tenant err = %v", err)
	}
}

func TestTenantIsolationAndRegionRequired(t *testing.T) {
	if _, err := NewTenant("tnt_a", "acme", "Acme", "", TierPooled, "t0"); err == nil {
		t.Fatal("missing region must fail")
	}
	if _, err := NewTenant("tnt_a", "acme", "Acme", "cn-east", IsolationTier("x"), "t0"); err == nil {
		t.Fatal("invalid tier must fail")
	}
	tn, _ := NewTenant("tnt_a", "acme", "Acme", "cn-east", TierSilo, "t0")
	if err := tn.AssignCell(""); err == nil {
		t.Fatal("empty cell must fail")
	}
	if err := tn.AssignCell("cell-a-01"); err != nil {
		t.Fatal(err)
	}
	if tn.HomeCell() != "cell-a-01" {
		t.Fatalf("cell = %q", tn.HomeCell())
	}
}
