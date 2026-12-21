package application_test

import (
	"context"
	"testing"

	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	tenantmem "github.com/anrror/Hiring/go/internal/tenant/adapters/memory"
	tenantapp "github.com/anrror/Hiring/go/internal/tenant/application"
)

type recordingAuditor struct {
	events []struct {
		tenantID string
		action   string
		entityID string
		meta     map[string]any
	}
}

func (a *recordingAuditor) RecordTenantEvent(_ context.Context, tenantID, action, entityID string, metadata map[string]any) error {
	a.events = append(a.events, struct {
		tenantID string
		action   string
		entityID string
		meta     map[string]any
	}{tenantID, action, entityID, metadata})
	return nil
}

func TestTenantLifecycleActionsAreAudited(t *testing.T) {
	repo := tenantmem.NewRepo()
	aud := &recordingAuditor{}
	svc := tenantapp.NewService(repo, clock.System{}).WithAuditor(aud)
	ctx := auth.With(context.Background(), auth.Principal{UserID: "platform-1", PlatformAdmin: true})

	v, err := svc.Create(ctx, tenantapp.CreateRequest{Slug: "audited", Name: "Audited", Region: "cn-east"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Suspend(ctx, v.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Reactivate(ctx, v.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AssignCell(ctx, v.ID, "cell-9"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Close(ctx, v.ID); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"platform.tenant_created",
		"platform.tenant_suspended",
		"platform.tenant_reactivated",
		"platform.tenant_cell_assigned",
		"platform.tenant_closed",
	}
	if len(aud.events) != len(want) {
		t.Fatalf("audited %d events, want %d: %+v", len(aud.events), len(want), aud.events)
	}
	for i, w := range want {
		if aud.events[i].action != w {
			t.Errorf("event %d action = %q, want %q", i, aud.events[i].action, w)
		}
		if aud.events[i].tenantID != v.ID {
			t.Errorf("event %d tenant = %q, want %q", i, aud.events[i].tenantID, v.ID)
		}
	}
	if aud.events[3].meta["cell"] != "cell-9" {
		t.Errorf("cell assignment metadata missing: %+v", aud.events[3].meta)
	}
	// A rejected transition must not be audited.
	if _, err := svc.Reactivate(ctx, v.ID); err == nil {
		t.Fatal("reopen closed tenant accepted")
	}
	if len(aud.events) != len(want) {
		t.Fatalf("failed transition produced an audit event: %+v", aud.events)
	}
}
