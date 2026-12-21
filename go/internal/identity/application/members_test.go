package application

import (
	"context"
	"errors"
	"testing"
	"time"

	memory "github.com/anrror/Hiring/go/internal/identity/adapters/memory"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/events"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
)

// membersSetup bootstraps tenant A with an admin and returns the service plus
// the admin's membership so tests can exercise team administration.
func membersSetup(t *testing.T) (*Service, *memory.Store, string) {
	t.Helper()
	store := memory.NewStore()
	svc := NewService(store, SimpleHasher{}, clock.Fixed{T: time.Unix(1000, 0)})
	ctx := context.Background()
	if _, err := svc.BootstrapTenant(ctx, BootstrapRequest{
		TenantID: "tnt_a", Email: "admin@example.com", Name: "Admin", Password: "secret123",
	}); err != nil {
		t.Fatal(err)
	}
	return svc, store, "a1"
}

func adminCtx(userID string) context.Context {
	ctx := tenant.With(context.Background(), tenant.ID("tnt_a"))
	return auth.With(ctx, auth.Principal{UserID: userID, TenantID: "tnt_a", Role: auth.RoleAdmin})
}

func recruiterCtx(userID string) context.Context {
	ctx := tenant.With(context.Background(), tenant.ID("tnt_a"))
	return auth.With(ctx, auth.Principal{UserID: userID, TenantID: "tnt_a", Role: auth.RoleRecruiter})
}

func TestListMembersAndAddMember(t *testing.T) {
	svc, _, _ := membersSetup(t)
	ctx := adminCtx("a1")
	members, err := svc.ListMembers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(members) != 1 || members[0].Role != "admin" {
		t.Fatalf("initial members = %+v", members)
	}
	v, err := svc.CreateMember(ctx, CreateMemberRequest{Email: "r@example.com", Name: "R", Password: "secret123", Role: "recruiter"})
	if err != nil {
		t.Fatal(err)
	}
	members, err = svc.ListMembers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(members) != 2 {
		t.Fatalf("members after add = %d, want 2", len(members))
	}
	found := false
	for _, m := range members {
		if m.UserID == v.ID && m.Role == "recruiter" && m.Active {
			found = true
		}
	}
	if !found {
		t.Fatalf("new member not listed: %+v", members)
	}
	// A recruiter (like the Node product and the admin UI) may list the team.
	rc := recruiterCtx(v.ID)
	team, err := svc.ListMembers(rc)
	if err != nil {
		t.Fatal(err)
	}
	if len(team) != 2 {
		t.Fatalf("recruiter should see the team, got %d rows", len(team))
	}
	// An interviewer/observer/auditor sees only their own row.
	iv := tenant.With(context.Background(), tenant.ID("tnt_a"))
	iv = auth.With(iv, auth.Principal{UserID: v.ID, TenantID: "tnt_a", Role: auth.RoleInterviewer})
	own, err := svc.ListMembers(iv)
	if err != nil {
		t.Fatal(err)
	}
	if len(own) != 1 || own[0].UserID != v.ID {
		t.Fatalf("interviewer should see only own row, got %+v", own)
	}
}

func TestChangeMemberRoleAndLastAdminInvariant(t *testing.T) {
	svc, _, _ := membersSetup(t)
	ctx := adminCtx("a1")
	members, _ := svc.ListMembers(ctx)
	adminMembership := members[0].MembershipID
	// The only admin cannot be demoted.
	if _, err := svc.ChangeMemberRole(ctx, adminMembership, "recruiter"); !isCode(err, "CONFLICT") {
		t.Fatalf("demoting last admin err = %v, want CONFLICT", err)
	}
	// Add a second admin, then the first can be demoted.
	second, err := svc.CreateMember(ctx, CreateMemberRequest{Email: "a2@example.com", Name: "A2", Password: "secret123", Role: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	members, _ = svc.ListMembers(ctx)
	var secondMembership string
	for _, m := range members {
		if m.UserID == second.ID {
			secondMembership = m.MembershipID
		}
	}
	v, err := svc.ChangeMemberRole(ctx, adminMembership, "recruiter")
	if err != nil {
		t.Fatalf("demote with second admin: %v", err)
	}
	if v.Role != "recruiter" {
		t.Fatalf("role = %s", v.Role)
	}
	// Now the second admin is the last one.
	if _, err := svc.ChangeMemberRole(ctx, secondMembership, "observer"); !isCode(err, "CONFLICT") {
		t.Fatalf("demoting last admin err = %v, want CONFLICT", err)
	}
	// Invalid role is rejected.
	if _, err := svc.ChangeMemberRole(ctx, secondMembership, "root"); !isCode(err, "VALIDATION") {
		t.Fatalf("invalid role err = %v, want VALIDATION", err)
	}
	// A recruiter cannot change roles.
	if _, err := svc.ChangeMemberRole(recruiterCtx("u2"), secondMembership, "recruiter"); !isCode(err, "FORBIDDEN") {
		t.Fatalf("recruiter change role err = %v, want FORBIDDEN", err)
	}
}

func TestDeactivateReactivateMember(t *testing.T) {
	svc, _, _ := membersSetup(t)
	ctx := adminCtx("a1")
	v, err := svc.CreateMember(ctx, CreateMemberRequest{Email: "r@example.com", Name: "R", Password: "secret123", Role: "recruiter"})
	if err != nil {
		t.Fatal(err)
	}
	members, _ := svc.ListMembers(ctx)
	var recMembership string
	for _, m := range members {
		if m.UserID == v.ID {
			recMembership = m.MembershipID
		}
	}
	// Deactivate and verify the member can no longer authenticate.
	if _, err := svc.DeactivateMember(ctx, recMembership); err != nil {
		t.Fatalf("deactivate: %v", err)
	}
	if _, err := svc.Login(context.Background(), "r@example.com", "secret123", "tnt_a"); err == nil {
		t.Fatal("deactivated member logged in")
	}
	members, _ = svc.ListMembers(ctx)
	for _, m := range members {
		if m.MembershipID == recMembership && m.Active {
			t.Fatal("deactivated member reported active")
		}
	}
	// Reactivate and login works again (the membership is reused, not recreated).
	if _, err := svc.ReactivateMember(ctx, recMembership); err != nil {
		t.Fatalf("reactivate: %v", err)
	}
	if _, err := svc.Login(context.Background(), "r@example.com", "secret123", "tnt_a"); err != nil {
		t.Fatalf("login after reactivate: %v", err)
	}
	// Reactivating an active membership is a conflict.
	if _, err := svc.ReactivateMember(ctx, recMembership); !isCode(err, "CONFLICT") {
		t.Fatalf("double reactivate err = %v", err)
	}
	// An admin cannot deactivate their own membership, even when another admin
	// exists. Log in as the seeded admin so the context carries its real user ID.
	res, err := svc.Login(context.Background(), "admin@example.com", "secret123", "tnt_a")
	if err != nil {
		t.Fatalf("seeded admin login: %v", err)
	}
	selfCtx := adminCtx(res.User.ID)
	if _, err := svc.DeactivateMember(selfCtx, recMembership); err != nil {
		t.Fatalf("deactivating another member: %v", err)
	}
	// The seeded admin is the last active admin now; self-deactivation must be
	// refused regardless of the invariant ordering.
	members, _ = svc.ListMembers(selfCtx)
	for _, m := range members {
		if m.UserID == res.User.ID {
			// Create a second admin so that the last-admin rule does not mask the
			// self-deactivation rule under test.
			if _, err := svc.CreateMember(selfCtx, CreateMemberRequest{Email: "a2@example.com", Name: "A2", Password: "secret123", Role: "admin"}); err != nil {
				t.Fatal(err)
			}
			if _, err := svc.DeactivateMember(selfCtx, m.MembershipID); !isCode(err, "CONFLICT") {
				t.Fatalf("self deactivation err = %v, want CONFLICT", err)
			}
			break
		}
	}
}

func TestMemberAdminCannotBeMachine(t *testing.T) {
	svc, _, _ := membersSetup(t)
	// A machine principal has role recruiter and is rejected by the admin guard.
	ctx := tenant.With(context.Background(), tenant.ID("tnt_a"))
	ctx = auth.With(ctx, auth.Principal{UserID: "apikey:k1", TenantID: "tnt_a", Membership: "k1", Machine: true, Scopes: []string{"jobs:read"}})
	if _, err := svc.ListMembers(ctx); err != nil {
		// A machine may list only itself (role recruiter -> non-admin); no member
		// rows match, so it must not enumerate the team.
		t.Fatalf("machine list members: %v", err)
	}
	members, _ := svc.ListMembers(ctx)
	if len(members) != 0 {
		t.Fatalf("machine enumerated %d member(s)", len(members))
	}
	if _, err := svc.CreateMember(ctx, CreateMemberRequest{Email: "x@example.com", Name: "X", Password: "secret123", Role: "admin"}); !isCode(err, "FORBIDDEN") {
		t.Fatalf("machine create member err = %v", err)
	}
}

func TestMemberTenantScoped(t *testing.T) {
	svc, _, _ := membersSetup(t)
	other := tenant.With(context.Background(), tenant.ID("tnt_b"))
	other = auth.With(other, auth.Principal{UserID: "b1", TenantID: "tnt_b", Role: auth.RoleAdmin})
	if _, err := svc.ChangeMemberRole(other, "mem_missing", "recruiter"); !isCode(err, "NOT_FOUND") {
		t.Fatalf("cross-tenant role change err = %v", err)
	}
	if _, err := svc.DeactivateMember(other, "mem_missing"); !isCode(err, "NOT_FOUND") {
		t.Fatalf("cross-tenant deactivate err = %v", err)
	}
}

func TestMemberEventsArePublished(t *testing.T) {
	bus := events.NewMemoryBus()
	seen := map[string]int{}
	bus.Subscribe("*", func(_ context.Context, env events.Envelope) error {
		seen[env.Name]++
		if env.TenantID != "tnt_a" {
			t.Errorf("event tenant = %q", env.TenantID)
		}
		return nil
	})
	store := memory.NewStore()
	svc := NewService(store, SimpleHasher{}, clock.Fixed{T: time.Unix(1000, 0)}).WithEventBus(bus)
	ctx := context.Background()
	if _, err := svc.BootstrapTenant(ctx, BootstrapRequest{TenantID: "tnt_a", Email: "admin@example.com", Name: "Admin", Password: "secret123"}); err != nil {
		t.Fatal(err)
	}
	admin := adminCtx("a1")
	v, err := svc.CreateMember(admin, CreateMemberRequest{Email: "r@example.com", Name: "R", Password: "secret123", Role: "recruiter"})
	if err != nil {
		t.Fatal(err)
	}
	if seen["identity.membership_created"] != 1 {
		t.Fatalf("membership_created count = %d", seen["identity.membership_created"])
	}
	members, _ := svc.ListMembers(admin)
	var memID string
	for _, m := range members {
		if m.UserID == v.ID {
			memID = m.MembershipID
		}
	}
	if _, err := svc.ChangeMemberRole(admin, memID, "interviewer"); err != nil {
		t.Fatal(err)
	}
	if seen["identity.role_changed"] != 1 {
		t.Fatalf("role_changed count = %d", seen["identity.role_changed"])
	}
	if _, err := svc.DeactivateMember(admin, memID); err != nil {
		t.Fatal(err)
	}
	if seen["identity.membership_deactivated"] != 1 {
		t.Fatalf("deactivated count = %d", seen["identity.membership_deactivated"])
	}
	if _, err := svc.ReactivateMember(admin, memID); err != nil {
		t.Fatal(err)
	}
	if seen["identity.membership_reactivated"] != 1 {
		t.Fatalf("reactivated count = %d", seen["identity.membership_reactivated"])
	}
}

func isCode(err error, code string) bool {
	var ae *apperr.Error
	return errors.As(err, &ae) && ae.Code == code
}
