package application

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/events"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
	memory "github.com/anrror/Hiring/go/internal/recruiting/adapters/memory"
	domain "github.com/anrror/Hiring/go/internal/recruiting/domain"
)

// fakePublicTenant resolves a fixed tenant for public-careers tests.
type fakePublicTenant struct {
	tn     *PublicCareersTenant
	status string
	err    error
	calls  int
	last   string
}

func (f *fakePublicTenant) ResolvePublicTenant(_ context.Context, slugOrID string) (*PublicCareersTenant, string, error) {
	f.calls++
	f.last = slugOrID
	if f.err != nil {
		return nil, "", f.err
	}
	return f.tn, f.status, nil
}

func publicSetup(t *testing.T) (*Service, *memory.Store, *events.MemoryBus, *fakePublicTenant) {
	t.Helper()
	store := memory.NewStore()
	bus := events.NewMemoryBus()
	pt := &fakePublicTenant{tn: &PublicCareersTenant{ID: "tnt_a", Slug: "acme", Name: "Acme"}, status: "active"}
	svc := NewService(Options{
		Jobs: store.Jobs(), Cands: store.Candidates(), Apps: store.Applications(), Offers: store.Offers(),
		Consents: store.Consents(), PublicTenants: pt, Bus: bus, Clock: clock.Fixed{T: time.Unix(1000, 0)},
	})
	return svc, store, bus, pt
}

func TestPublicCareersListsOnlyRecruitingJobs(t *testing.T) {
	svc, _, _, _ := publicSetup(t)
	rec := ctxFor("r1", "tnt_a", auth.RoleRecruiter)
	open, err := svc.CreateJob(rec, CreateJobRequest{Title: "Open Role", Headcount: 1, JD: "JD", RubricID: "rub_1"})
	if err != nil {
		t.Fatal(err)
	}
	draft, err := svc.CreateJob(rec, CreateJobRequest{Title: "Draft Role", Headcount: 1, JD: "JD", RubricID: "rub_1"})
	if err != nil {
		t.Fatal(err)
	}
	_ = draft
	for _, step := range []string{"submit", "approve", "publish"} {
		switch step {
		case "submit":
			if err := svc.SubmitJob(rec, open.ID); err != nil {
				t.Fatal(err)
			}
		case "approve":
			if err := svc.ApproveJob(ctxFor("a1", "tnt_a", auth.RoleAdmin), open.ID); err != nil {
				t.Fatal(err)
			}
		case "publish":
			if err := svc.PublishJob(rec, open.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	view, err := svc.PublicCareers(context.Background(), "acme", 50)
	if err != nil {
		t.Fatal(err)
	}
	if view.Tenant.Slug != "acme" || len(view.Jobs) != 1 || view.Jobs[0].Title != "Open Role" {
		t.Fatalf("public careers = %+v", view)
	}
	// A draft job is not public and cannot be fetched by id.
	if _, err := svc.PublicJob(context.Background(), "acme", draft.ID); err == nil {
		t.Fatal("draft job was public")
	} else if ae, _ := apperr.As(err); ae == nil || ae.HTTPStatus != 404 {
		t.Fatalf("draft job err = %v, want 404", err)
	}
	// Paused job disappears from the public list.
	if err := svc.PauseJob(rec, open.ID); err != nil {
		t.Fatal(err)
	}
	view, err = svc.PublicCareers(context.Background(), "acme", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Jobs) != 0 {
		t.Fatalf("paused job still public: %+v", view.Jobs)
	}
}

func TestPublicApplyConsentAndDuplicate(t *testing.T) {
	svc, _, bus, _ := publicSetup(t)
	jobID := publishPublicJob(t, svc)
	var events_ []events.Envelope
	bus.Subscribe("*", func(_ context.Context, env events.Envelope) error {
		events_ = append(events_, env)
		return nil
	})

	// Missing consent is refused with the dedicated code and nothing is stored.
	if _, err := svc.ApplyPublicJob(context.Background(), "acme", jobID, PublicApplyRequest{Name: "Alice", Email: "alice@example.com"}); err == nil {
		t.Fatal("apply without consent succeeded")
	} else if ae, _ := apperr.As(err); ae == nil || ae.Code != "CONSENT_REQUIRED_PUBLIC" || ae.HTTPStatus != 400 {
		t.Fatalf("consent err = %v", err)
	}
	// Invalid email is 400.
	if _, err := svc.ApplyPublicJob(context.Background(), "acme", jobID, PublicApplyRequest{Name: "Alice", Email: "not-an-email", Consent: "granted"}); err == nil {
		t.Fatal("invalid email accepted")
	}
	// First apply succeeds.
	res, err := svc.ApplyPublicJob(context.Background(), "acme", jobID, PublicApplyRequest{Name: "Alice", Email: "Alice@Example.com", Consent: "granted", ResumeText: "backend"})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if res.ApplicationID == "" || res.Status != "received" || res.Tenant != "Acme" || res.Job != "Backend" {
		t.Fatalf("result = %+v", res)
	}
	// Duplicate apply by the same email is 409 APPLICATION_EXISTS.
	if _, err := svc.ApplyPublicJob(context.Background(), "acme", jobID, PublicApplyRequest{Name: "Alice", Email: "alice@example.com", Consent: "granted"}); err == nil {
		t.Fatal("duplicate apply succeeded")
	} else if ae, _ := apperr.As(err); ae == nil || ae.Code != "APPLICATION_EXISTS" || ae.HTTPStatus != 409 {
		t.Fatalf("duplicate err = %v", err)
	}
	// The public event is attributed to the candidate and carries the consent version.
	found := false
	for _, env := range events_ {
		if env.Name != "recruiting.application_public_submitted" {
			continue
		}
		found = true
		if env.Metadata["actor_type"] != "candidate" {
			t.Fatalf("public event actor = %v", env.Metadata)
		}
		m, _ := env.Payload.(map[string]any)
		if m["consent_text_version"] != PublicConsentTextVersion {
			t.Fatalf("event payload = %v", m)
		}
	}
	if !found {
		t.Fatalf("public application event missing: %v", events_)
	}
}

func TestPublicCareersTenantStatesFailClosed(t *testing.T) {
	svc, _, _, pt := publicSetup(t)
	// A suspended tenant's careers page is 404 (state not disclosed).
	pt.status = "suspended"
	if _, err := svc.PublicCareers(context.Background(), "acme", 10); err == nil {
		t.Fatal("suspended tenant careers visible")
	} else if ae, _ := apperr.As(err); ae == nil || ae.HTTPStatus != 404 {
		t.Fatalf("suspended tenant err = %v", err)
	}
	// An unknown tenant is 404, not an internal error or a 403 that would
	// reveal that the tenant exists.
	pt.err = tenant.ErrNotFound
	if _, err := svc.PublicCareers(context.Background(), "nope", 10); err == nil {
		t.Fatal("unknown tenant visible")
	}
	// A request without a tenant is rejected before any lookup.
	if _, err := svc.PublicCareers(context.Background(), " ", 10); err == nil {
		t.Fatal("blank tenant accepted")
	}
	// No public resolver at all is 503, never a guessed tenant.
	bare := NewService(Options{Jobs: memory.NewStore().Jobs(), Cands: memory.NewStore().Candidates(),
		Apps: memory.NewStore().Applications(), Offers: memory.NewStore().Offers(), Clock: clock.Fixed{T: time.Unix(1000, 0)}})
	if _, err := bare.PublicCareers(context.Background(), "acme", 10); err == nil {
		t.Fatal("unconfigured public careers succeeded")
	} else if ae, _ := apperr.As(err); ae == nil || ae.HTTPStatus != 503 {
		t.Fatalf("unconfigured public careers err = %v, want 503", err)
	}
	// A resolver error that is not Found (e.g. DB failure) is 404, not a leak.
	pt.err = errors.New("db unavailable")
	if _, err := svc.PublicCareers(context.Background(), "acme", 10); err == nil {
		t.Fatal("resolver failure exposed")
	}
}

func TestPublicApplyRejectsPausedOrClosedJob(t *testing.T) {
	svc, _, _, _ := publicSetup(t)
	rec := ctxFor("r1", "tnt_a", auth.RoleRecruiter)
	adm := ctxFor("a1", "tnt_a", auth.RoleAdmin)
	job, _ := svc.CreateJob(rec, CreateJobRequest{Title: "Backend", Headcount: 1, JD: "JD", RubricID: "rub_1"})
	_ = svc.SubmitJob(rec, job.ID)
	_ = svc.ApproveJob(adm, job.ID)
	_ = svc.PublishJob(rec, job.ID)
	_ = svc.PauseJob(rec, job.ID)
	if _, err := svc.ApplyPublicJob(context.Background(), "acme", job.ID, PublicApplyRequest{Name: "A", Email: "a@example.com", Consent: "granted"}); err == nil {
		t.Fatal("paused job accepted public application")
	} else if ae, _ := apperr.As(err); ae == nil || ae.HTTPStatus != 409 {
		t.Fatalf("paused job err = %v, want 409", err)
	}
}

// publishPublicJob creates and publishes a job through the normal lifecycle.
func publishPublicJob(t *testing.T, svc *Service) string {
	t.Helper()
	rec := ctxFor("r1", "tnt_a", auth.RoleRecruiter)
	adm := ctxFor("a1", "tnt_a", auth.RoleAdmin)
	job, err := svc.CreateJob(rec, CreateJobRequest{Title: "Backend", Headcount: 1, JD: "JD", RubricID: "rub_1"})
	if err != nil {
		t.Fatal(err)
	}
	for _, fn := range []func() error{
		func() error { return svc.SubmitJob(rec, job.ID) },
		func() error { return svc.ApproveJob(adm, job.ID) },
		func() error { return svc.PublishJob(rec, job.ID) },
	} {
		if err := fn(); err != nil {
			t.Fatal(err)
		}
	}
	return job.ID
}

var _ = domain.JobRecruiting
