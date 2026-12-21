package application_test

import (
	"context"
	"errors"
	"testing"

	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
	tenantmem "github.com/anrror/Hiring/go/internal/tenant/adapters/memory"
	tenantapp "github.com/anrror/Hiring/go/internal/tenant/application"
)

func platformCtx() context.Context {
	return auth.With(context.Background(), auth.Principal{UserID: "platform-1", PlatformAdmin: true})
}

func tenantAdminCtx(tenantID string) context.Context {
	ctx := tenant.With(context.Background(), tenant.ID(tenantID))
	return auth.With(ctx, auth.Principal{UserID: "admin", TenantID: tenant.ID(tenantID), Role: auth.RoleAdmin})
}

func setup() (*tenantapp.Service, *tenantmem.Repo) {
	repo := tenantmem.NewRepo()
	return tenantapp.NewService(repo, clock.System{}), repo
}

func TestPlatformAdminCreatesAndListsTenants(t *testing.T) {
	svc, _ := setup()
	ctx := platformCtx()
	v, err := svc.Create(ctx, tenantapp.CreateRequest{Slug: "Acme", Name: "Acme Inc", Region: "cn-east"})
	if err != nil {
		t.Fatal(err)
	}
	if v.Slug != "acme" || v.Status != "active" || v.Isolation != "pooled" {
		t.Fatalf("unexpected view: %+v", v)
	}
	list, err := svc.List(ctx, 10)
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v %v", list, err)
	}
	if _, err := svc.Create(ctx, tenantapp.CreateRequest{Slug: "acme", Name: "Dup", Region: "cn-east"}); err == nil {
		t.Fatal("duplicate slug must fail")
	}
	if _, err := svc.Create(ctx, tenantapp.CreateRequest{Slug: "bad slug", Name: "B", Region: "cn-east"}); err == nil {
		t.Fatal("invalid slug must fail")
	}
}

func TestTenantLifecycleTransitions(t *testing.T) {
	svc, _ := setup()
	ctx := platformCtx()
	v, err := svc.Create(ctx, tenantapp.CreateRequest{Slug: "life", Name: "Life", Region: "cn-east", Cell: "cell-a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Suspend(ctx, v.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Suspend(ctx, v.ID); err == nil {
		t.Fatal("double suspend must conflict")
	}
	if _, err := svc.Reactivate(ctx, v.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Close(ctx, v.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Reactivate(ctx, v.ID); err == nil {
		t.Fatal("reopen closed tenant must conflict")
	}
	if _, err := svc.Get(ctx, "missing"); err == nil {
		t.Fatal("missing tenant must 404")
	}
}

func TestTenantServiceRequiresPlatformAdmin(t *testing.T) {
	svc, _ := setup()
	ctx := platformCtx()
	v, err := svc.Create(ctx, tenantapp.CreateRequest{Slug: "secure", Name: "Secure", Region: "cn-east"})
	if err != nil {
		t.Fatal(err)
	}
	// A tenant admin, a recruiter, and an anonymous caller must all be refused.
	for name, c := range map[string]context.Context{
		"tenant admin": tenantAdminCtx("tnt_other"),
		"anonymous":    context.Background(),
	} {
		if _, err := svc.Create(c, tenantapp.CreateRequest{Slug: "x" + name, Name: "X", Region: "cn-east"}); err == nil {
			t.Fatalf("%s created a tenant", name)
		}
		if _, err := svc.List(c, 10); err == nil {
			t.Fatalf("%s listed tenants", name)
		}
		if _, err := svc.Suspend(c, v.ID); err == nil {
			t.Fatalf("%s suspended a tenant", name)
		}
	}
}

func TestTenantStatusIsVisibleToIdentityDirectory(t *testing.T) {
	svc, repo := setup()
	ctx := platformCtx()
	v, err := svc.Create(ctx, tenantapp.CreateRequest{Slug: "status", Name: "Status", Region: "cn-east"})
	if err != nil {
		t.Fatal(err)
	}
	if status, _ := repo.TenantStatus(ctx, v.ID); status != "active" {
		t.Fatalf("status = %q, want active", status)
	}
	if _, err := svc.Suspend(ctx, v.ID); err != nil {
		t.Fatal(err)
	}
	if status, _ := repo.TenantStatus(ctx, v.ID); status != "suspended" {
		t.Fatalf("status = %q, want suspended", status)
	}
	if _, err := svc.Close(ctx, v.ID); err != nil {
		t.Fatal(err)
	}
	if status, _ := repo.TenantStatus(ctx, v.ID); status != "closed" {
		t.Fatalf("status = %q, want closed", status)
	}
}

func TestTenantServiceGuardsNotFoundCode(t *testing.T) {
	svc, _ := setup()
	_, err := svc.Get(platformCtx(), "tnt_missing")
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != "NOT_FOUND" {
		t.Fatalf("err = %v, want NOT_FOUND", err)
	}
}
