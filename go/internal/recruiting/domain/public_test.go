package domain

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// TestNewPublicApplicationValidation verifies the public application enforces
// tenant/job/candidate/consent-version and raises exactly one candidate-
// attributed event with the accepted notice version.
func TestNewPublicApplicationValidation(t *testing.T) {
	now := time.Unix(1000, 0)
	if _, err := NewPublicApplication("", "j1", "c1", "careers_page", "v1", now); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty tenant err = %v", err)
	}
	if _, err := NewPublicApplication("tnt_a", "", "c1", "careers_page", "v1", now); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty job err = %v", err)
	}
	if _, err := NewPublicApplication("tnt_a", "j1", "", "careers_page", "v1", now); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty candidate err = %v", err)
	}
	if _, err := NewPublicApplication("tnt_a", "j1", "c1", "careers_page", " ", now); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty consent version err = %v", err)
	}
	a, err := NewPublicApplication("tnt_a", "j1", "c1", "careers_page", "v1", now)
	if err != nil {
		t.Fatal(err)
	}
	if a.Stage() != StageNew || a.Source() != "careers_page" {
		t.Fatalf("application = %+v", a)
	}
	evs := a.Events()
	if len(evs) != 1 || evs[0].Name != "recruiting.application_public_submitted" {
		t.Fatalf("events = %v", evs)
	}
	m, _ := evs[0].Payload.(map[string]any)
	if m["consent_text_version"] != "v1" || m["application_id"] != a.ID() {
		t.Fatalf("payload = %v", m)
	}
	if evs[0].Metadata["actor_type"] != "candidate" || evs[0].Metadata["actor_id"] != "c1" {
		t.Fatalf("meta = %v", evs[0].Metadata)
	}
}

// TestApplicantConsentValidation verifies required fields, length caps, and
// that a consent record is always granted (there is no other status).
func TestApplicantConsentValidation(t *testing.T) {
	now := time.Unix(1000, 0)
	if _, err := NewApplicantConsent("", "a1", "c1", "v1", "", "", now); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty tenant err = %v", err)
	}
	if _, err := NewApplicantConsent("tnt_a", "", "c1", "v1", "", "", now); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty application err = %v", err)
	}
	if _, err := NewApplicantConsent("tnt_a", "a1", "", "v1", "", "", now); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty candidate err = %v", err)
	}
	if _, err := NewApplicantConsent("tnt_a", "a1", "c1", "", "", "", now); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty version err = %v", err)
	}
	if _, err := NewApplicantConsent("tnt_a", "a1", "c1", strings.Repeat("v", 40), "", "", now); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("long version err = %v", err)
	}
	c, err := NewApplicantConsent("tnt_a", "a1", "c1", "v1", strings.Repeat("i", 100), strings.Repeat("u", 500), now)
	if err != nil {
		t.Fatal(err)
	}
	if c.Status() != "granted" || len(c.IP()) > 64 || len(c.UserAgent()) > 300 {
		t.Fatalf("consent caps: ip=%d ua=%d status=%s", len(c.IP()), len(c.UserAgent()), c.Status())
	}
}
