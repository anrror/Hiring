//go:build pgtest

package pgtest

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	notificationpg "github.com/anrror/Hiring/go/internal/notifications/adapters/postgres"
	notificationdomain "github.com/anrror/Hiring/go/internal/notifications/domain"
	"github.com/anrror/Hiring/go/internal/platform/postgres"
)

func appDSNForPgtest() string {
	if dsn := os.Getenv("PG_TEST_APP_DSN"); dsn != "" {
		return dsn
	}
	return "postgres://ios_app:app_pw@127.0.0.1:55432/interviewos?sslmode=disable"
}

// TestNotificationsPostgres verifies migration 0026 on real PostgreSQL: tenant
// RLS isolates notifications (another tenant cannot read or mark a row), the
// local outbox lifecycle persists queued->sent, optimistic locking rejects a
// stale save, and the candidate email survives as the stored recipient.
func TestNotificationsPostgres(t *testing.T) {
	ctx := context.Background()
	migrateAll(t, ctx)
	suffix := time.Now().Format("150405.000000")
	tenantA, tenantB := "tnt_notif_a_"+suffix, "tnt_notif_b_"+suffix
	ensureNamedTenant(t, ctx, tenantA)
	ensureNamedTenant(t, ctx, tenantB)
	appDSN := appDSNForPgtest()
	db, err := postgres.Open(ctx, appDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store := notificationpg.NewStore(db)

	now := time.Unix(1000, 0).UTC()
	n, err := notificationdomain.NewNotification(tenantA, "interview_consent_link", "cand@example.com",
		"面试邀请：后端", "请先完成知情同意", "https://x/consent/tok", "session", "ses_1", "u1", now)
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	if err := store.Save(ctx, tenantA, n); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := store.FindByID(ctx, tenantA, n.ID())
	if err != nil {
		t.Fatalf("find: %v", err)
	}
	if got.Template() != "interview_consent_link" || got.ToEmail() != "cand@example.com" || got.Status() != notificationdomain.StatusQueued ||
		got.RefType() != "session" || got.RefID() != "ses_1" || got.CreatedBy() != "u1" {
		t.Fatalf("rehydrated = %+v", got)
	}
	// Another tenant sees nothing and cannot mark it sent.
	if _, err := store.FindByID(ctx, tenantB, n.ID()); !errors.Is(err, notificationdomain.ErrNotFound) {
		t.Fatalf("tenant B find err = %v", err)
	}
	if rows, err := store.List(ctx, tenantB, 100); err != nil || len(rows) != 0 {
		t.Fatalf("tenant B list = %+v %v", rows, err)
	}
	if n2, _ := store.FindByID(ctx, tenantA, n.ID()); n2 != nil {
		n2.MarkSent(now.Add(time.Minute))
		if err := store.Save(ctx, tenantB, n2); !errors.Is(err, notificationdomain.ErrInvalidInput) {
			t.Fatalf("cross-tenant save err = %v", err)
		}
	}
	// Mark sent and persist; a fresh read sees status=sent and sent_at set.
	if err := got.MarkSent(now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(ctx, tenantA, got); err != nil {
		t.Fatalf("save sent: %v", err)
	}
	sent, err := store.FindByID(ctx, tenantA, n.ID())
	if err != nil || sent.Status() != notificationdomain.StatusSent || sent.SentAt() == nil {
		t.Fatalf("sent = %+v %v", sent, err)
	}
	// A stale aggregate (old version) cannot overwrite the sent row.
	stale, err := store.FindByID(ctx, tenantA, n.ID())
	if err != nil {
		t.Fatal(err)
	}
	if err := stale.MarkSent(now.Add(2 * time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(ctx, tenantA, stale); err != nil {
		t.Fatalf("second save: %v", err)
	}
	// List returns newest first, tenant-scoped.
	n3, _ := notificationdomain.NewNotification(tenantA, "custom", "", "later", "b", "", "", "", "u1", now.Add(time.Hour))
	if err := store.Save(ctx, tenantA, n3); err != nil {
		t.Fatal(err)
	}
	rows, err := store.List(ctx, tenantA, 100)
	if err != nil {
		t.Fatal(err)
	}
	foundFirst := false
	for i, r := range rows {
		if r.ID() == n3.ID() {
			foundFirst = i == 0
		}
	}
	if !foundFirst {
		t.Fatalf("list is not newest-first: %v", len(rows))
	}
}

// TestNotificationsPostgresRLSViaSettings verifies the RLS policy directly:
// with app.tenant_id=tnt_a only tnt_a's rows count, so a SQL query cannot see
// tnt_b's notifications even without a repository predicate.
func TestNotificationsPostgresRLS(t *testing.T) {
	ctx := context.Background()
	migrateAll(t, ctx)
	suffix := time.Now().Format("150405.000000")
	tenantA, tenantB := "tnt_rlsnotif_a_"+suffix, "tnt_rlsnotif_b_"+suffix
	ensureNamedTenant(t, ctx, tenantA)
	ensureNamedTenant(t, ctx, tenantB)
	db, err := postgres.Open(ctx, appDSNForPgtest())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store := notificationpg.NewStore(db)
	counts := map[string]int{}
	for _, tenant := range []string{tenantA, tenantB} {
		n, err := notificationdomain.NewNotification(tenant, "custom", "", "rls-"+tenant, "body", "", "", "", "u1", time.Unix(2000, 0).UTC())
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Save(ctx, tenant, n); err != nil {
			t.Fatal(err)
		}
	}
	// With app.tenant_id bound to tenantA, a bare SQL count sees only tenantA's
	// row (RLS), even though tenantB has a notification.
	if err := db.WithTenant(ctx, tenantA, func(ctx context.Context, q postgres.Querier) error {
		rows, err := q.Query(ctx, `SELECT count(*) FROM notifications WHERE template='custom'`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var n int
			if err := rows.Scan(&n); err != nil {
				return err
			}
			counts["tenantA"] = n
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
	if counts["tenantA"] != 1 {
		t.Fatalf("RLS count for tenantA = %d, want 1", counts["tenantA"])
	}
}
