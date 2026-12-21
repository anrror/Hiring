package application

import (
	"context"
	"strings"
	"testing"
	"time"

	domain "github.com/anrror/Hiring/go/internal/audit/domain"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
)

func auditCtx(userID, tenantID string, role auth.Role) context.Context {
	ctx := tenant.With(context.Background(), tenant.ID(tenantID))
	return auth.With(ctx, auth.Principal{UserID: userID, TenantID: tenant.ID(tenantID), Role: role})
}

func seedAuditEntries(t *testing.T, svc *Service, ctx context.Context) {
	t.Helper()
	entries := []struct {
		action, entityType, entityID string
		meta                         map[string]any
	}{
		{"recruiting.job_created", "recruiting", "job_1", map[string]any{"title": "Backend"}},
		{"interview.consent_granted", "interview", "ses_1", map[string]any{"scopes": []string{"recording"}}},
		{"billing.payment_confirmed", "billing", "intent_1", nil},
	}
	for _, e := range entries {
		if err := svc.Record(ctx, "tnt_a", domain.ActorUser, "u1", e.action, e.entityType, e.entityID, e.meta); err != nil {
			t.Fatal(err)
		}
	}
}

// TestExportAuditCSV verifies the CSV shape: BOM, CRLF header, quoted cells,
// metadata as JSON, newest-first order, the action prefix filter, and that the
// export itself is recorded as audit.exported.
func TestExportAuditCSV(t *testing.T) {
	svc := NewService(NewMemoryRepo(), clock.Fixed{T: time.Unix(1_700_000_000, 0)})
	admin := auditCtx("a1", "tnt_a", auth.RoleAdmin)
	auditor := auditCtx("u1", "tnt_a", auth.RoleAuditor)
	seedAuditEntries(t, svc, admin)

	body, err := svc.ExportAudit(auditor, "")
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	if !strings.HasPrefix(body, "\uFEFF") {
		t.Fatal("export missing UTF-8 BOM")
	}
	lines := strings.Split(strings.TrimSuffix(strings.TrimPrefix(body, "\uFEFF"), "\r\n"), "\r\n")
	if len(lines) != 4 { // header + 3 seeded entries; the export entry is post-snapshot
		t.Fatalf("lines = %d: %q", len(lines), lines)
	}
	if lines[0] != `time,action,actor_type,actor_id,entity_type,entity_id,tenant_id,metadata` {
		t.Fatalf("header = %q", lines[0])
	}
	// Newest first: the last recorded entry is the first data row. Fields are
	// CSV-quoted only when they contain separators/quotes; the metadata cell is
	// always quoted JSON with doubled embedded quotes.
	if !strings.Contains(lines[1], `billing.payment_confirmed`) || !strings.HasSuffix(lines[1], `,{}`) {
		t.Fatalf("first row = %q", lines[1])
	}
	if !strings.Contains(lines[3], `recruiting.job_created`) || !strings.Contains(lines[3], `{""title"":""Backend""}`) {
		t.Fatalf("last row = %q", lines[3])
	}
	// The filter keeps only the matching prefix.
	filtered, err := svc.ExportAudit(admin, "interview.")
	if err != nil {
		t.Fatal(err)
	}
	filteredLines := strings.Split(strings.TrimSuffix(strings.TrimPrefix(filtered, "\uFEFF"), "\r\n"), "\r\n")
	if len(filteredLines) != 2 || !strings.Contains(filteredLines[1], `interview.consent_granted`) {
		t.Fatalf("filtered = %q", filteredLines)
	}
	// The export recorded itself: audit.exported exists with metadata rows.
	entries, err := svc.List(admin, 100)
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, e := range entries {
		if e.Action == "audit.exported" {
			found++
			if e.ActorType != domain.ActorUser || e.ActorID == "" {
				t.Fatalf("audit.exported actor = %s/%s", e.ActorType, e.ActorID)
			}
			if e.EntityType != "audit_log" || e.EntityID != "" {
				t.Fatalf("audit.exported entity = %s/%s", e.EntityType, e.EntityID)
			}
			if e.Metadata["action_filter"] != "" && e.Metadata["action_filter"] != "interview." {
				t.Fatalf("audit.exported metadata = %v", e.Metadata)
			}
		}
	}
	if found != 2 {
		t.Fatalf("audit.exported entries = %d, want 2", found)
	}
}

// TestExportAuditRoles verifies that recruiters, interviewers, observers, and
// unauthenticated callers cannot export: only admins and auditors may, matching
// the list rule.
func TestExportAuditRoles(t *testing.T) {
	svc := NewService(NewMemoryRepo(), clock.Fixed{T: time.Unix(1_700_000_000, 0)})
	admin := auditCtx("a1", "tnt_a", auth.RoleAdmin)
	seedAuditEntries(t, svc, admin)
	for _, role := range []auth.Role{auth.RoleRecruiter, auth.RoleInterviewer, auth.RoleObserver} {
		if _, err := svc.ExportAudit(auditCtx("u2", "tnt_a", role), ""); err == nil {
			t.Fatalf("%s export succeeded", role)
		}
	}
	if _, err := svc.ExportAudit(context.Background(), ""); err == nil {
		t.Fatal("unauthenticated export succeeded")
	}
	// Another tenant's admin exports only its own (empty) chain and records its
	// own audit.exported there; it cannot see tnt_a rows.
	other := auditCtx("a2", "tnt_b", auth.RoleAdmin)
	body, err := svc.ExportAudit(other, "")
	if err != nil {
		t.Fatalf("other tenant export: %v", err)
	}
	if strings.Contains(body, "tnt_a") || strings.Contains(body, "recruiting.job_created") {
		t.Fatalf("other tenant export leaked rows: %q", body)
	}
	// A machine credential is refused at the service boundary.
	machine := auditCtx("apikey:k1", "tnt_a", auth.RoleAdmin)
	machine = auth.With(machine, auth.Principal{UserID: "apikey:k1", TenantID: "tnt_a", Role: auth.RoleAdmin, Machine: true})
	if _, err := svc.ExportAudit(machine, ""); err == nil {
		t.Fatal("machine export succeeded")
	}
}
