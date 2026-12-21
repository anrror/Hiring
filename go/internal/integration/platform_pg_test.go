//go:build pgtest

package integration_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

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

func platformAdminCtx() context.Context {
	return auth.With(context.Background(), auth.Principal{UserID: "platform-test", PlatformAdmin: true})
}

func migratePlatformTests(t *testing.T, ctx context.Context) *postgres.DB {
	t.Helper()
	files, err := filepath.Glob("../../migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := postgres.Migrate(ctx, pgHTTPMigDSN, files...); err != nil {
		t.Fatal(err)
	}
	appDB, err := postgres.Open(ctx, pgHTTPAppDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(appDB.Close)
	return appDB
}

// TestPlatformTenantControlPlane verifies the real PostgreSQL control plane:
//   - platform identity bootstrap/login uses the DB-backed session table;
//   - tenant create/list/suspend work under platform RLS reads and per-tenant
//     writes;
//   - a normal (non-platform) transaction cannot see tenants it does not own.
func TestPlatformTenantControlPlane(t *testing.T) {
	ctx := context.Background()
	appDB := migratePlatformTests(t, ctx)
	ident := identityapp.NewService(identitypg.NewStore(appDB), identityapp.DefaultScryptParams(), clock.System{})
	tenants := tenantapp.NewService(tenantpg.NewRepo(appDB), clock.System{})

	const email = "platform-ops@example.com"
	if _, err := ident.BootstrapPlatformAdmin(ctx, email, "Platform Ops", "secret123"); err != nil {
		t.Logf("bootstrap platform admin (may already exist): %v", err)
	}
	login, err := ident.LoginPlatform(ctx, email, "secret123")
	if err != nil {
		t.Fatalf("platform login: %v", err)
	}
	p, err := ident.AuthenticatePlatform(ctx, login.Token)
	if err != nil || !p.PlatformAdmin || p.TenantID != "" {
		t.Fatalf("authenticate platform: principal=%+v err=%v", p, err)
	}
	// The platform session must not work as a tenant session.
	if _, err := ident.Authenticate(ctx, login.Token); err == nil {
		t.Fatal("platform session accepted as tenant session")
	}

	// Use the real principal for guard checks. The slug is unique per run so the
	// test is repeatable even though each run closes its tenant.
	ctx = auth.With(ctx, p)
	slug := "plat-" + idgen.New("t")[2:14]
	v, err := tenants.Create(ctx, tenantapp.CreateRequest{Slug: slug, Name: "Platform Test", Region: "cn-east"})
	if err != nil {
		// A previous run may have created this tenant. Reuse it by slug so the
		// test is repeatable and still exercises list/suspend/assign-cell.
		list0, listErr := tenants.List(ctx, 200)
		if listErr != nil {
			t.Fatalf("create tenant: %v (relookup: %v)", err, listErr)
		}
		for i := range list0 {
			if list0[i].Slug == slug {
				v = &list0[i]
				break
			}
		}
		if v == nil {
			t.Fatalf("create tenant: %v", err)
		}
		if v.Status == "closed" {
			t.Skipf("tenant %s from a previous run is closed; skipping repeatability check", slug)
		}
		if v.Status != "active" {
			t.Skipf("tenant %s from a previous run is %s; skipping repeatability check", slug, v.Status)
		}
	}
	// Reset lifecycle to active when reusing an old suspended tenant.
	if v.Status == "suspended" {
		reactivated, err := tenants.Reactivate(ctx, v.ID)
		if err != nil {
			t.Fatalf("reactivate reused tenant: %v", err)
		}
		v = reactivated
	}
	if v.Slug != slug || v.Status != "active" {
		t.Fatalf("unexpected tenant: %+v", v)
	}
	t.Cleanup(func() {
		// Close rather than delete to preserve auditability.
		_, _ = tenants.Close(ctx, v.ID)
	})
	if _, err := tenants.Create(ctx, tenantapp.CreateRequest{Slug: slug, Name: "Dup", Region: "cn-east"}); err == nil {
		t.Fatal("duplicate slug accepted")
	}
	list, err := tenants.List(ctx, 100)
	if err != nil {
		t.Fatalf("list tenants: %v", err)
	}
	found := false
	for _, row := range list {
		if row.ID == v.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("created tenant not in control-plane list")
	}
	suspended, err := tenants.Suspend(ctx, v.ID)
	if err != nil {
		t.Fatalf("suspend: %v", err)
	}
	if suspended.Status != "suspended" {
		t.Fatalf("status = %s, want suspended", suspended.Status)
	}
	if _, err := tenants.Suspend(ctx, v.ID); err == nil {
		t.Fatal("double suspend accepted")
	}
	cellView, err := tenants.AssignCell(ctx, v.ID, "cell-test-01")
	if err != nil || cellView.HomeCell != "cell-test-01" {
		t.Fatalf("assign cell: view=%+v err=%v", cellView, err)
	}

	// A raw tenant transaction (no platform setting) must see only its own row;
	// a tenant id that owns nothing sees zero tenants.
	err = appDB.WithTenant(ctx, "tnt_does_not_exist", func(txCtx context.Context, q postgres.Querier) error {
		var count int
		if err := q.QueryRow(txCtx, "SELECT count(*) FROM tenants").Scan(&count); err != nil {
			return err
		}
		if count != 0 {
			t.Fatalf("tenant transaction saw %d tenants", count)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("tenant-scoped count: %v", err)
	}

	// Tenant admin context must not be able to create tenants.
	tenantAdmin := tenant.With(context.Background(), tenant.ID(v.ID))
	tenantAdmin = auth.With(tenantAdmin, auth.Principal{UserID: "ta", TenantID: tenant.ID(v.ID), Role: auth.RoleAdmin})
	if _, err := tenants.Create(tenantAdmin, tenantapp.CreateRequest{Slug: "nope-test", Name: "N", Region: "cn-east"}); err == nil {
		t.Fatal("tenant admin created a tenant")
	}
	_ = errors.New
}
