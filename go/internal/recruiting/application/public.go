package application

import (
	"context"
	"errors"
	"strings"

	"github.com/anrror/Hiring/go/internal/platform/apperr"
	domain "github.com/anrror/Hiring/go/internal/recruiting/domain"
)

// Public careers surface.
//
// The public careers page is unauthenticated: no tenant session exists. Tenant
// resolution is a narrow port supplied by the composition root (the tenant
// repository's PublicFind, which PostgreSQL restricts to the requested tenant
// via the tenant_public_careers policy). A request must name the tenant by slug
// or id; nothing is read across tenants.
//
// Only a recruiting job is public. Draft, pending, approved-but-unpublished,
// paused and closed jobs are all invisible (404), and their existence is not
// disclosed. Applying is consent-gated: the candidate must send
// consent=granted, the accepted privacy notice version is recorded, and the
// candidate's application is attributed to the candidate in the audit chain.
// Duplicate applications by the same email for the same job are 409.

// PublicCareersTenant is the tenant information the public careers page may
// show. It is deliberately minimal: no internal fields, no config, no key refs.
type PublicCareersTenant struct {
	ID   string `json:"id"`
	Slug string `json:"slug"`
	Name string `json:"name"`
}

// PublicCareersJob is the public view of a recruiting job.
type PublicCareersJob struct {
	ID           string   `json:"id"`
	Title        string   `json:"title"`
	Dept         string   `json:"dept,omitempty"`
	Location     string   `json:"location,omitempty"`
	Headcount    int      `json:"headcount"`
	JD           string   `json:"jd,omitempty"`
	Requirements []string `json:"requirements"`
}

// PublicCareersView is one public job detail with its privacy notice.
type PublicCareersView struct {
	Tenant             PublicCareersTenant `json:"tenant"`
	Job                PublicCareersJob    `json:"job"`
	ConsentTextVersion string              `json:"consent_text_version"`
	PrivacyNotice      string              `json:"privacy_notice"`
}

// PublicCareersList is the public careers page index: the active tenant's open
// (recruiting) jobs. It never returns jobs of another tenant.
type PublicCareersList struct {
	Tenant PublicCareersTenant `json:"tenant"`
	Jobs   []PublicCareersJob  `json:"jobs"`
}

// PublicApplicationResult is the response to a public application. It carries
// no candidate PII and no internal identifiers beyond the application id.
type PublicApplicationResult struct {
	ApplicationID string `json:"application_id"`
	Job           string `json:"job"`
	Tenant        string `json:"tenant"`
	Status        string `json:"status"`
}

// PublicCareersTenantResolver resolves a tenant by slug or id for the public
// careers surface. Implementations must scope the read to the requested tenant
// and must never return another tenant or list tenants. A suspended/closed
// tenant is returned so the caller can refuse it without disclosing the state.
type PublicCareersTenantResolver interface {
	ResolvePublicTenant(ctx context.Context, slugOrID string) (*PublicCareersTenant, string, error)
}

// Public consent policy. A version bump requires publishing a new notice; the
// request records which version the candidate accepted. Withdrawing consent
// for a public application is handled through the tenant's candidate pipeline,
// not implicitly by editing the consent record (it is append-only).
const (
	PublicConsentTextVersion = "v1"
	PublicPrivacyNotice      = "Your application information is used only for recruitment evaluation for this role. Interview recording, transcription and AI evidence require separate consent. You can contact the company to withdraw your application and delete your information."
	publicApplyConsent       = "granted"
	maxPublicResumeRunes     = 20000
)

func toPublicJob(j *domain.Job) PublicCareersJob {
	return PublicCareersJob{ID: j.ID(), Title: j.Title(), Dept: j.Dept(), Location: j.Location(),
		Headcount: j.Headcount(), JD: j.JD(), Requirements: j.Requirements()}
}

// publicTenant validates the resolver result and refuses a tenant that is not
// active. A suspended or closed tenant's public careers page is gone (404) so
// the state is not disclosed.
func (s *Service) publicTenant(ctx context.Context, slugOrID string) (*PublicCareersTenant, error) {
	if strings.TrimSpace(slugOrID) == "" {
		return nil, apperr.Invalid("tenant is required")
	}
	if s.publicTenants == nil {
		return nil, apperr.Unavailable("PUBLIC_CAREERS_NOT_CONFIGURED", "public careers is not configured")
	}
	tn, status, err := s.publicTenants.ResolvePublicTenant(ctx, slugOrID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil, apperr.NotFound("careers page not found")
		}
		var ae *apperr.Error
		if errors.As(err, &ae) {
			return nil, ae
		}
		// Treat an unknown tenant exactly like an unknown job: no enumeration.
		return nil, apperr.NotFound("careers page not found")
	}
	if tn == nil || status != "active" {
		return nil, apperr.NotFound("careers page not found")
	}
	return tn, nil
}

// PublicCareers returns the tenant's open jobs for the public careers page.
func (s *Service) PublicCareers(ctx context.Context, slugOrID string, limit int) (*PublicCareersList, error) {
	tn, err := s.publicTenant(ctx, slugOrID)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	// Public reads are not user-authenticated; the tenant is passed explicitly
	// and the repository runs under the tenant's RLS transaction.
	rows, err := s.jobs.ListPublic(ctx, tn.ID, limit)
	if err != nil {
		return nil, mapErr(err)
	}
	jobs := make([]PublicCareersJob, 0, len(rows))
	for _, j := range rows {
		jobs = append(jobs, toPublicJob(j))
	}
	return &PublicCareersList{Tenant: *tn, Jobs: jobs}, nil
}

// PublicJob returns one recruiting job's public detail plus the privacy notice.
// A job that is not recruiting (or does not exist / belongs to another tenant)
// is 404.
func (s *Service) PublicJob(ctx context.Context, slugOrID, jobID string) (*PublicCareersView, error) {
	tn, err := s.publicTenant(ctx, slugOrID)
	if err != nil {
		return nil, err
	}
	j, err := s.jobs.FindByID(ctx, tn.ID, jobID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil, apperr.NotFound("job not found or not open")
		}
		return nil, mapErr(err)
	}
	if j.Status() != domain.JobRecruiting {
		return nil, apperr.NotFound("job not found or not open")
	}
	return &PublicCareersView{Tenant: *tn, Job: toPublicJob(j), ConsentTextVersion: PublicConsentTextVersion,
		PrivacyNotice: PublicPrivacyNotice}, nil
}

// PublicApplyRequest is the public application payload. Consent is mandatory.
type PublicApplyRequest struct {
	Name       string
	Email      string
	Phone      string
	ResumeText string
	Consent    string
	IP         string
	UserAgent  string
}

// ApplyPublicJob creates a consent-gated public application. It reuses an
// existing candidate of the tenant with the same email (no duplicate people),
// rejects a duplicate application for the same job with 409, records the
// consent text version accepted, and attributes the audit events to the
// candidate rather than to a tenant user.
func (s *Service) ApplyPublicJob(ctx context.Context, slugOrID, jobID string, req PublicApplyRequest) (*PublicApplicationResult, error) {
	tn, err := s.publicTenant(ctx, slugOrID)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 200 {
		return nil, apperr.Invalid("name is required")
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if email != "" && !looksLikeEmail(email) {
		return nil, apperr.Invalid("email format is invalid")
	}
	if strings.TrimSpace(req.Consent) != publicApplyConsent {
		return nil, apperr.New("CONSENT_REQUIRED_PUBLIC", "privacy consent is required to submit an application", 400)
	}
	if len([]rune(req.ResumeText)) > maxPublicResumeRunes {
		return nil, apperr.Invalid("resume text is too long")
	}
	j, err := s.jobs.FindByID(ctx, tn.ID, jobID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil, apperr.NotFound("job not found or not open")
		}
		return nil, mapErr(err)
	}
	if j.Status() != domain.JobRecruiting {
		// Paused/closed jobs do not accept public applications; draft and
		// unpublished jobs are not public at all.
		return nil, apperr.Conflict("job is not open for applications")
	}

	// Find-or-create the candidate by email within this tenant.
	var cand *domain.Candidate
	if email != "" {
		existing, findErr := s.cands.FindByEmail(ctx, tn.ID, email)
		if findErr == nil {
			cand = existing
		} else if !errors.Is(findErr, domain.ErrNotFound) {
			return nil, mapErr(findErr)
		}
	}
	if cand == nil {
		created, cerr := domain.NewCandidate(tn.ID, name, email, req.Phone, "careers_page", req.ResumeText, s.clock.Now())
		if cerr != nil {
			return nil, apperr.Invalid(cerr.Error())
		}
		if err := s.cands.Save(ctx, tn.ID, created); err != nil {
			return nil, mapErr(err)
		}
		cand = created
	}
	// Duplicate application guard: same candidate and job already exists.
	if _, err := s.apps.FindByJobCandidate(ctx, tn.ID, jobID, cand.ID()); err == nil {
		return nil, apperr.ConflictCode("APPLICATION_EXISTS", "you have already applied to this job")
	} else if !errors.Is(err, domain.ErrNotFound) {
		return nil, mapErr(err)
	}
	app, err := domain.NewPublicApplication(tn.ID, jobID, cand.ID(), "careers_page", PublicConsentTextVersion, s.clock.Now())
	if err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	if err := s.apps.Save(ctx, tn.ID, app); err != nil {
		if errors.Is(err, domain.ErrDuplicate) {
			return nil, apperr.ConflictCode("APPLICATION_EXISTS", "you have already applied to this job")
		}
		return nil, mapErr(err)
	}
	consent, err := domain.NewApplicantConsent(tn.ID, app.ID(), cand.ID(), PublicConsentTextVersion, req.IP, req.UserAgent, s.clock.Now())
	if err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	if s.consents == nil {
		// Consent is a precondition of a public application; without a consent
		// store the application must not be accepted.
		return nil, apperr.Unavailable("PUBLIC_CONSENT_NOT_CONFIGURED", "public application consent storage is not configured")
	}
	if err := s.consents.Save(ctx, tn.ID, consent); err != nil {
		if errors.Is(err, domain.ErrDuplicate) {
			return nil, apperr.ConflictCode("APPLICATION_EXISTS", "you have already applied to this job")
		}
		return nil, mapErr(err)
	}
	// The public application event is attributed to the candidate. NewPublicApplication
	// raised exactly one event (recruiting.application_public_submitted). It is
	// published with the candidate context because the request has no tenant
	// member principal.
	events := app.Events()
	if len(events) != 1 {
		app.ClearEvents()
		return nil, apperr.Internal(nil)
	}
	if err := s.publishOne(publicActorContext(ctx, cand.ID()), tn.ID, events[0]); err != nil {
		return nil, err
	}
	app.ClearEvents()
	return &PublicApplicationResult{ApplicationID: app.ID(), Job: j.Title(), Tenant: tn.Name, Status: "received"}, nil
}

func looksLikeEmail(s string) bool {
	at := strings.Index(s, "@")
	if at <= 0 || at == len(s)-1 || strings.Contains(s, " ") {
		return false
	}
	dot := strings.LastIndex(s[at+1:], ".")
	return dot > 0 && dot < len(s[at+1:])-1
}
