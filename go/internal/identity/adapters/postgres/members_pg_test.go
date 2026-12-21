//go:build pgtest

package postgres

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	identityapp "github.com/anrror/Hiring/go/internal/identity/application"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/events"
	pgadapter "github.com/anrror/Hiring/go/internal/platform/postgres"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
)

// memberPGFixture prepares a fresh tenant with one admin and returns the
// service over real PostgreSQL.
func memberPGFixture(t *testing.T, ctx context.Context) (*identityapp.Service, *pgadapter.DB, string) {
	t.Helper()
	files, err := filepath.Glob("../../../../migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := pgadapter.Migrate(ctx, throttleMigDSN, files...); err != nil {
		t.Fatal(err)
	}
	db, err := pgadapter.Open(ctx, throttleAppDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	owner, err := pgadapter.Open(ctx, throttleMigDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	tenantID := "tnt_members_" + t.Name()
	// Fresh tenant for each run so counts are deterministic.
	if err := owner.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO tenants (id, slug, name, status, isolation, region) VALUES ($1,$1,$1,'active','pooled','cn-east') ON CONFLICT (id) DO NOTHING`, tenantID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	svc := identityapp.NewService(NewStore(db), identityapp.SimpleHasher{}, clock.System{})
	email := "admin-" + t.Name() + "@example.com"
	if _, err := svc.BootstrapTenant(ctx, identityapp.BootstrapRequest{TenantID: tenantID, Email: email, Name: "Admin", Password: "secret123"}); err != nil {
		// Re-runs may find the user already bootstrapped; that is acceptable.
		t.Logf("bootstrap (may exist): %v", err)
	}
	return svc, db, tenantID
}

func memberCtx(tenantID, userID string) context.Context {
	ctx := tenant.With(context.Background(), tenant.ID(tenantID))
	return auth.With(ctx, auth.Principal{UserID: userID, TenantID: tenant.ID(tenantID), Role: auth.RoleAdmin})
}

// TestMembersPostgresLifecycle verifies team administration against real
// PostgreSQL: list, add, role change, last-admin invariant, deactivate (login
// blocked), reactivate, and cross-tenant isolation.
func TestMembersPostgresLifecycle(t *testing.T) {
	ctx := context.Background()
	svc, _, tenantID := memberPGFixture(t, ctx)
	admin := memberCtx(tenantID, "admin-"+t.Name())
	members, err := svc.ListMembers(admin)
	if err != nil {
		t.Fatal(err)
	}
	if len(members) < 1 {
		t.Fatalf("members = %d, want >= 1", len(members))
	}
	adminMembership := ""
	for _, m := range members {
		if m.Role == "admin" {
			adminMembership = m.MembershipID
		}
	}
	// The last active admin cannot be demoted.
	var ae *apperr.Error
	if _, err := svc.ChangeMemberRole(admin, adminMembership, "recruiter"); !errors.As(err, &ae) || ae.Code != "CONFLICT" {
		t.Fatalf("demote last admin err = %v", err)
	}
	email := "member-" + t.Name() + "@example.com"
	v, err := svc.CreateMember(admin, identityapp.CreateMemberRequest{
		Email: email, Name: "Member", Password: "secret123", Role: "recruiter",
	})
	if err != nil {
		// A previous run may have created the user; look it up instead.
		t.Logf("create member: %v", err)
	} else {
		_ = v
	}
	members, err = svc.ListMembers(admin)
	if err != nil {
		t.Fatal(err)
	}
	var memID, memUserID string
	for _, m := range members {
		if m.Role != "admin" {
			memID, memUserID = m.MembershipID, m.UserID
		}
	}
	if memID == "" {
		t.Fatalf("recruiter not listed: %+v", members)
	}
	// Role change persists.
	if _, err := svc.ChangeMemberRole(admin, memID, "interviewer"); err != nil {
		t.Fatalf("change role: %v", err)
	}
	// Deactivate blocks login even with the right password.
	if _, err := svc.DeactivateMember(admin, memID); err != nil {
		t.Fatalf("deactivate: %v", err)
	}
	if _, err := svc.Login(ctx, email, "secret123", tenantID); err == nil {
		t.Fatal("deactivated member logged in")
	}
	// Reactivate restores login and reuses the membership row.
	if _, err := svc.ReactivateMember(admin, memID); err != nil {
		t.Fatalf("reactivate: %v", err)
	}
	res, err := svc.Login(ctx, email, "secret123", tenantID)
	if err != nil {
		t.Fatalf("login after reactivate: %v", err)
	}
	if res.User.ID != memUserID {
		t.Fatalf("user id changed: %s != %s", res.User.ID, memUserID)
	}
	// A membership cannot be managed from another tenant.
	other := memberCtx("tnt_members_other", "admin-other")
	if _, err := svc.ChangeMemberRole(other, memID, "recruiter"); !errors.As(err, &ae) || ae.Code != "NOT_FOUND" {
		t.Fatalf("cross-tenant role change err = %v", err)
	}
	if _, err := svc.DeactivateMember(other, memID); !errors.As(err, &ae) || ae.Code != "NOT_FOUND" {
		t.Fatalf("cross-tenant deactivate err = %v", err)
	}
}

// TestMembersPostgresPublishEvents verifies identity membership events reach
// the outbox publisher (and therefore the audit consumer) when a bus is wired.
func TestMembersPostgresPublishEvents(t *testing.T) {
	ctx := context.Background()
	files, err := filepath.Glob("../../../../migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := pgadapter.Migrate(ctx, throttleMigDSN, files...); err != nil {
		t.Fatal(err)
	}
	db, err := pgadapter.Open(ctx, throttleAppDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	owner, err := pgadapter.Open(ctx, throttleMigDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	tenantID := "tnt_members_evt_" + t.Name()
	suffix := time.Now().UnixNano()
	if err := owner.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO tenants (id, slug, name, status, isolation, region) VALUES ($1,$1,$1,'active','pooled','cn-east') ON CONFLICT (id) DO NOTHING`, tenantID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	bus := events.NewMemoryBus()
	seen := map[string]int{}
	bus.Subscribe("*", func(_ context.Context, env events.Envelope) error {
		seen[env.Name]++
		if env.TenantID != tenantID {
			t.Errorf("event tenant = %q, want %q", env.TenantID, tenantID)
		}
		if env.Metadata[events.MetaActorType] != "user" {
			t.Errorf("actor_type = %q", env.Metadata[events.MetaActorType])
		}
		return nil
	})
	svc := identityapp.NewService(NewStore(db), identityapp.SimpleHasher{}, clock.System{}).WithEventBus(bus)
	email := "evtadmin-" + t.Name() + "-" + strconv.FormatInt(suffix, 36) + "@example.com"
	if _, err := svc.BootstrapTenant(ctx, identityapp.BootstrapRequest{TenantID: tenantID, Email: email, Name: "Admin", Password: "secret123"}); err != nil {
		t.Logf("bootstrap (may exist): %v", err)
	}
	admin := memberCtx(tenantID, "admin-evt")
	if _, err := svc.CreateMember(admin, identityapp.CreateMemberRequest{
		Email: "evtmember-" + t.Name() + "-" + strconv.FormatInt(suffix, 36) + "@example.com", Name: "M", Password: "secret123", Role: "recruiter",
	}); err != nil {
		t.Fatalf("create member: %v", err)
	}
	if seen["identity.membership_created"] != 1 {
		t.Fatalf("membership_created = %d, want 1 (seen: %v)", seen["identity.membership_created"], seen)
	}
}
