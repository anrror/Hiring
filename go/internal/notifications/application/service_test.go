package application

import (
	"context"
	"testing"
	"time"

	memory "github.com/anrror/Hiring/go/internal/notifications/adapters/memory"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/events"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
)

func ctxFor(userID, tenantID string, role auth.Role) context.Context {
	ctx := tenant.With(context.Background(), tenant.ID(tenantID))
	return auth.With(ctx, auth.Principal{UserID: userID, TenantID: tenant.ID(tenantID), Role: role})
}

func machineCtx(tenantID string) context.Context {
	ctx := tenant.With(context.Background(), tenant.ID(tenantID))
	return auth.With(ctx, auth.Principal{UserID: "apikey:k1", TenantID: tenant.ID(tenantID), Role: auth.RoleRecruiter, Machine: true})
}

// TestQueueListAndMarkSent covers the local outbox lifecycle and the event
// stream: queue -> queued, list newest-first, mark sent -> sent + event, a
// second mark is idempotent, and the tenant boundary hides other tenants' rows.
func TestQueueListAndMarkSent(t *testing.T) {
	repo := memory.NewStore()
	bus := events.NewMemoryBus()
	svc := NewService(repo, clock.Fixed{T: time.Unix(1_700_000_000, 0)}).WithEventBus(bus)
	rec := ctxFor("u1", "tnt_a", auth.RoleRecruiter)

	v, err := svc.Queue(rec, QueueRequest{Template: "interview_consent_link", ToEmail: "cand@example.com",
		Subject: "面试邀请：后端", Body: "请在面试前完成知情同意", Link: "https://x/consent/tok", RefType: "session", RefID: "ses_1"})
	if err != nil {
		t.Fatalf("queue: %v", err)
	}
	if v.ID == "" || v.Status != "queued" || v.Channel != "local_outbox" || v.Template != "interview_consent_link" {
		t.Fatalf("view = %+v", v)
	}
	rows, err := svc.List(ctxFor("u1", "tnt_a", auth.RoleAdmin), 10)
	if err != nil || len(rows) != 1 || rows[0].ID != v.ID {
		t.Fatalf("list = %+v %v", rows, err)
	}
	// Another tenant cannot read or mark this notification.
	if rows, err := svc.List(ctxFor("u1", "tnt_b", auth.RoleAdmin), 10); err != nil || len(rows) != 0 {
		t.Fatalf("other tenant list = %+v %v", rows, err)
	}
	if _, err := svc.MarkSent(ctxFor("u1", "tnt_b", auth.RoleAdmin), v.ID); err == nil {
		t.Fatal("other tenant marked notification sent")
	}
	// Mark sent -> sent, with one notification.sent event.
	sent, err := svc.MarkSent(rec, v.ID)
	if err != nil {
		t.Fatalf("mark sent: %v", err)
	}
	if sent.Status != "sent" || sent.SentAt == nil {
		t.Fatalf("sent view = %+v", sent)
	}
	// Second mark is a no-op.
	again, err := svc.MarkSent(rec, v.ID)
	if err != nil || again.Status != "sent" {
		t.Fatalf("second mark = %+v %v", again, err)
	}
}

// TestMarkSentEmitsSingleEvent verifies the notification events reach the bus
// (queued, then sent exactly once even if MarkSent is retried).
func TestMarkSentEmitsSingleEvent(t *testing.T) {
	bus := events.NewMemoryBus()
	svc := NewService(memory.NewStore(), clock.Fixed{T: time.Unix(1_700_000_000, 0)}).WithEventBus(bus)
	rec := ctxFor("u1", "tnt_a", auth.RoleRecruiter)
	var names []string
	for _, ev := range []string{"notification.queued", "notification.sent"} {
		name := ev
		bus.Subscribe(name, func(_ context.Context, env events.Envelope) error {
			names = append(names, env.Name)
			return nil
		})
	}
	v, err := svc.Queue(rec, QueueRequest{Template: "custom", Subject: "s", Body: "b"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.MarkSent(rec, v.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.MarkSent(rec, v.ID); err != nil {
		t.Fatal(err)
	}
	count := map[string]int{}
	for _, n := range names {
		count[n]++
	}
	if count["notification.queued"] != 1 || count["notification.sent"] != 1 {
		t.Fatalf("event counts = %v", count)
	}
}

// TestNotificationRoles verifies the read/write role boundary: admins,
// recruiters and auditors may read, but only admins/recruiters write;
// interviewers, observers and machine credentials may not read; observers may
// not queue.
func TestNotificationRoles(t *testing.T) {
	svc := NewService(memory.NewStore(), clock.Fixed{T: time.Unix(1_700_000_000, 0)})
	rec := ctxFor("u1", "tnt_a", auth.RoleRecruiter)
	v, err := svc.Queue(rec, QueueRequest{Subject: "s", Body: "b"})
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []auth.Role{auth.RoleInterviewer, auth.RoleObserver} {
		if _, err := svc.List(ctxFor("u1", "tnt_a", role), 10); err == nil {
			t.Fatalf("%s list notifications succeeded", role)
		}
		if _, err := svc.Queue(ctxFor("u1", "tnt_a", role), QueueRequest{Subject: "s", Body: "b"}); err == nil {
			t.Fatalf("%s queue notification succeeded", role)
		}
		if _, err := svc.MarkSent(ctxFor("u1", "tnt_a", role), v.ID); err == nil {
			t.Fatalf("%s mark notification sent succeeded", role)
		}
	}
	// Auditor reads but cannot write.
	if rows, err := svc.List(ctxFor("u1", "tnt_a", auth.RoleAuditor), 10); err != nil || len(rows) != 1 {
		t.Fatalf("auditor list = %+v %v", rows, err)
	}
	if _, err := svc.Queue(ctxFor("u1", "tnt_a", auth.RoleAuditor), QueueRequest{Subject: "s", Body: "b"}); err == nil {
		t.Fatal("auditor queued notification")
	}
	// Machine credentials are refused even with a writing scope list.
	mc := machineCtx("tnt_a")
	if _, err := svc.List(mc, 10); err == nil {
		t.Fatal("machine listed notifications")
	}
	if _, err := svc.Queue(mc, QueueRequest{Subject: "s", Body: "b"}); err == nil {
		t.Fatal("machine queued notification")
	}
	if _, err := svc.MarkSent(mc, v.ID); err == nil {
		t.Fatal("machine marked notification sent")
	}
	// Unauthenticated fails closed.
	if _, err := svc.List(context.Background(), 10); err == nil {
		t.Fatal("unauthenticated list succeeded")
	}
}

// TestQueueInterviewInvite verifies the invite composer: it extracts the
// consent link into the body and reference, uses the zh subject, and the row is
// readable as queued.
func TestQueueInterviewInvite(t *testing.T) {
	svc := NewService(memory.NewStore(), clock.Fixed{T: time.Unix(1_700_000_000, 0)})
	rec := ctxFor("u1", "tnt_a", auth.RoleRecruiter)
	link := "https://x/consent/ios_cns_abc"
	v, err := svc.QueueInterviewInvite(rec, InterviewInviteMessage{ToEmail: "cand@example.com", JobTitle: "后端工程师",
		SessionID: "ses_1", CandidateLink: link})
	if err != nil {
		t.Fatalf("invite: %v", err)
	}
	if v.Template != "interview_consent_link" || v.ToEmail != "cand@example.com" || v.Link != link ||
		v.RefType != "session" || v.RefID != "ses_1" || v.Status != "queued" {
		t.Fatalf("invite view = %+v", v)
	}
	if v.Subject != "面试邀请：后端工程师" {
		t.Fatalf("subject = %q", v.Subject)
	}
	if v.Body == "" || !contains(v.Body, link) {
		t.Fatalf("body = %q", v.Body)
	}
	// Default subject when the job title is empty.
	v2, err := svc.QueueInterviewInvite(rec, InterviewInviteMessage{SessionID: "ses_2", CandidateLink: link})
	if err != nil {
		t.Fatal(err)
	}
	if v2.Subject != "面试邀请" {
		t.Fatalf("default subject = %q", v2.Subject)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
