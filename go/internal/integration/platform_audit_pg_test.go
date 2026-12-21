//go:build pgtest

package integration

import (
	"context"
	"path/filepath"
	"testing"

	auditpg "github.com/anrror/Hiring/go/internal/audit/adapters/postgres"
	auditapp "github.com/anrror/Hiring/go/internal/audit/application"
	identitypg "github.com/anrror/Hiring/go/internal/identity/adapters/postgres"
	identityapp "github.com/anrror/Hiring/go/internal/identity/application"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/idgen"
	"github.com/anrror/Hiring/go/internal/platform/postgres"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
	tenantpg "github.com/anrror/Hiring/go/internal/tenant/adapters/postgres"
	tenantapp "github.com/anrror/Hiring/go/internal/tenant/application"
)

// TestPlatformActionsAppearInTenantAuditChain verifies that platform-admin
// control-plane actions are written to the audited tenant's append-only chain
// with the operator as actor and actor_scope=platform.
func TestPlatformActionsAppearInTenantAuditChain(t *testing.T) {
	ctx := context.Background()
	files, err := filepath.Glob("../../migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	migDSN := "postgres://ios_migrator:mig_pw@127.0.0.1:55432/interviewos?sslmode=disable"
	if err := postgres.Migrate(ctx, migDSN, files...); err != nil {
		t.Fatal(err)
	}
	appDB, err := postgres.Open(ctx, appDSNForTest())
	if err != nil {
		t.Fatal(err)
	}
	defer appDB.Close()

	ident := identityapp.NewService(identitypg.NewStore(appDB), identityapp.DefaultScryptParams(), clock.System{}).
		WithTenantDirectory(tenantpg.NewRepo(appDB))
	platformEmail := "audit-platform@example.com"
	if _, err := ident.BootstrapPlatformAdmin(ctx, platformEmail, "Audit Ops", "secret123"); err != nil {
		t.Logf("bootstrap platform (may exist): %v", err)
	}
	login, err := ident.LoginPlatform(ctx, platformEmail, "secret123")
	if err != nil {
		t.Fatal(err)
	}
	p, err := ident.AuthenticatePlatform(ctx, login.Token)
	if err != nil {
		t.Fatal(err)
	}
	platCtx := auth.With(ctx, p)

	auditSvc := auditapp.NewService(auditpg.NewRepo(appDB), clock.System{})
	tenants := tenantapp.NewService(tenantpg.NewRepo(appDB), clock.System{}).WithAuditor(newTenantAuditor(auditSvc))
	slug := "audit-" + idgen.New("t")[2:10]
	v, err := tenants.Create(platCtx, tenantapp.CreateRequest{Slug: slug, Name: "Audit Tenant", Region: "cn-east"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = tenants.Close(platCtx, v.ID) })
	if _, err := tenants.Suspend(platCtx, v.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := tenants.Reactivate(platCtx, v.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := tenants.AssignCell(platCtx, v.ID, "cell-audit-1"); err != nil {
		t.Fatal(err)
	}

	reader := auth.With(ctx, auth.Principal{UserID: "auditor", TenantID: tenant.ID(v.ID), Role: auth.RoleAuditor})
	reader = tenant.With(reader, tenant.ID(v.ID))
	entries, err := auditSvc.List(reader, 200)
	if err != nil {
		t.Fatalf("audit list: %v", err)
	}
	seen := map[string]bool{}
	for _, e := range entries {
		if e.TenantID != v.ID {
			t.Fatalf("audit row tenant=%q, want %q", e.TenantID, v.ID)
		}
		seen[e.Action] = true
		switch e.Action {
		case "platform.tenant_created", "platform.tenant_suspended", "platform.tenant_reactivated", "platform.tenant_cell_assigned":
			if e.ActorType != "user" || e.ActorID != p.UserID {
				t.Errorf("%s actor = %s/%s, want user/%s", e.Action, e.ActorType, e.ActorID, p.UserID)
			}
			if e.Metadata["actor_scope"] != "platform" {
				t.Errorf("%s actor_scope = %v", e.Action, e.Metadata["actor_scope"])
			}
		}
	}
	for _, action := range []string{"platform.tenant_created", "platform.tenant_suspended", "platform.tenant_reactivated", "platform.tenant_cell_assigned"} {
		if !seen[action] {
			t.Errorf("audit chain missing %s", action)
		}
	}
}
