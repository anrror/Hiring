package domain

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestNewNotificationValidation(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	// Valid notification, default subject and template.
	n, err := NewNotification("tnt_a", "", "cand@example.com", "", "hello", "https://x/consent/t", "session", "ses_1", "u1", now)
	if err != nil {
		t.Fatalf("valid: %v", err)
	}
	if n.Template() != "custom" || n.Subject() != "通知" || n.Status() != StatusQueued || n.Channel() != ChannelLocalOutbox {
		t.Fatalf("defaults = %q %q %s %s", n.Template(), n.Subject(), n.Status(), n.Channel())
	}
	if n.ToEmail() != "cand@example.com" {
		t.Fatalf("email = %q", n.ToEmail())
	}
	if len(n.Events()) != 1 || n.Events()[0].Name != "notification.queued" {
		t.Fatalf("events = %+v", n.Events())
	}
	// Missing tenant, bad email, over-long fields.
	if _, err := NewNotification("", "t", "a@b.co", "s", "b", "", "", "", "u", now); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("missing tenant err = %v", err)
	}
	if _, err := NewNotification("tnt_a", "t", "not-an-email", "s", "b", "", "", "", "u", now); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad email err = %v", err)
	}
	if _, err := NewNotification("tnt_a", "t", "a@b.co", strings.Repeat("x", 201), "b", "", "", "", "u", now); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("long subject err = %v", err)
	}
	if _, err := NewNotification("tnt_a", "t", "a@b.co", "s", strings.Repeat("x", 4001), "", "", "", "u", now); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("long body err = %v", err)
	}
	// Empty recipient is allowed (the outbox is also for internal notes).
	if _, err := NewNotification("tnt_a", "t", "", "s", "b", "", "", "", "u", now); err != nil {
		t.Fatalf("empty recipient: %v", err)
	}
}

func TestMarkSentIsIdempotent(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	n, err := NewNotification("tnt_a", "t", "a@b.co", "s", "b", "", "session", "ses_1", "u", now)
	if err != nil {
		t.Fatal(err)
	}
	n.ClearEvents()
	if err := n.MarkSent(now.Add(time.Minute)); err != nil {
		t.Fatalf("mark: %v", err)
	}
	if n.Status() != StatusSent || n.SentAt() == nil || !n.SentAt().Equal(now.Add(time.Minute)) {
		t.Fatalf("after mark = %s %v", n.Status(), n.SentAt())
	}
	if len(n.Events()) != 1 || n.Events()[0].Name != "notification.sent" {
		t.Fatalf("events = %+v", n.Events())
	}
	// Marking again is a no-op and raises no second event.
	n.ClearEvents()
	firstSent := *n.SentAt()
	if err := n.MarkSent(now.Add(time.Hour)); err != nil {
		t.Fatalf("second mark: %v", err)
	}
	if !n.SentAt().Equal(firstSent) || len(n.Events()) != 0 {
		t.Fatalf("second mark changed sent_at or raised events: %v %+v", n.SentAt(), n.Events())
	}
}
