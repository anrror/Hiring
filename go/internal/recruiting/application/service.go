// Package application holds recruiting use cases: jobs, applications and
// offers. It coordinates the Recruiting domain with Interview and Audit via
// events and explicit application services; cross-context writes use events,
// not shared repositories.
package application

import (
	"context"
	"errors"

	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/ddd"
	"github.com/anrror/Hiring/go/internal/platform/events"
	domain "github.com/anrror/Hiring/go/internal/recruiting/domain"
)

type Service struct {
	jobs          domain.JobRepository
	cands         domain.CandidateRepository
	apps          domain.ApplicationRepository
	offers        domain.OfferRepository
	consents      domain.ConsentRepository
	publicTenants PublicCareersTenantResolver
	bus           events.Bus
	clock         clock.Clock
}

type Options struct {
	Jobs          domain.JobRepository
	Cands         domain.CandidateRepository
	Apps          domain.ApplicationRepository
	Offers        domain.OfferRepository
	Consents      domain.ConsentRepository
	PublicTenants PublicCareersTenantResolver
	Bus           events.Bus
	Clock         clock.Clock
}

func NewService(o Options) *Service {
	clk := o.Clock
	if clk == nil {
		clk = clock.System{}
	}
	return &Service{jobs: o.Jobs, cands: o.Cands, apps: o.Apps, offers: o.Offers,
		consents: o.Consents, publicTenants: o.PublicTenants, bus: o.Bus, clock: clk}
}

// WithPublicCareers enables the unauthenticated careers surface. Without a
// tenant resolver the public endpoints return 503 instead of guessing a tenant.
func (s *Service) WithPublicCareers(consents domain.ConsentRepository, resolver PublicCareersTenantResolver) *Service {
	s.consents = consents
	s.publicTenants = resolver
	return s
}

func (s *Service) CreateJob(ctx context.Context, req CreateJobRequest) (*JobView, error) {
	p, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	j, err := domain.NewJob(string(tid), req.Title, req.Dept, req.Location, req.Headcount, req.JD, req.Requirements, req.RubricID, p.UserID, s.clock.Now())
	if err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	if err := s.jobs.Save(ctx, string(tid), j); err != nil {
		return nil, mapErr(err)
	}
	if err := s.publish(ctx, string(tid), j.Events()); err != nil {
		return nil, err
	}
	j.ClearEvents()
	return toJobView(j), nil
}

func (s *Service) ListJobs(ctx context.Context, limit int) ([]JobView, error) {
	_, tid, err := auth.Guard(ctx)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := s.jobs.List(ctx, string(tid), limit)
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]JobView, 0, len(rows))
	for _, j := range rows {
		out = append(out, *toJobView(j))
	}
	return out, nil
}

func (s *Service) SubmitJob(ctx context.Context, jobID string) error {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return err
	}
	j, err := s.jobs.FindByID(ctx, string(tid), jobID)
	if err != nil {
		return mapErr(err)
	}
	if err := j.SubmitForApproval(s.clock.Now()); err != nil {
		return mapDomainErr(err)
	}
	if err := s.jobs.Save(ctx, string(tid), j); err != nil {
		return mapErr(err)
	}
	return s.publish(ctx, string(tid), j.Events())
}

func (s *Service) ApproveJob(ctx context.Context, jobID string) error {
	p, tid, err := auth.Guard(ctx, auth.RoleAdmin)
	if err != nil {
		return err
	}
	j, err := s.jobs.FindByID(ctx, string(tid), jobID)
	if err != nil {
		return mapErr(err)
	}
	if err := j.Approve(p.UserID, s.clock.Now()); err != nil {
		return mapDomainErr(err)
	}
	if err := s.jobs.Save(ctx, string(tid), j); err != nil {
		return mapErr(err)
	}
	return s.publish(ctx, string(tid), j.Events())
}

func (s *Service) PublishJob(ctx context.Context, jobID string) error {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return err
	}
	j, err := s.jobs.FindByID(ctx, string(tid), jobID)
	if err != nil {
		return mapErr(err)
	}
	if err := j.Publish(s.clock.Now()); err != nil {
		return mapDomainErr(err)
	}
	if err := s.jobs.Save(ctx, string(tid), j); err != nil {
		return mapErr(err)
	}
	return s.publish(ctx, string(tid), j.Events())
}

// PauseJob takes a recruiting job offline without closing it. Paused jobs no
// longer accept new applications at the use-case layer (CreateApplication
// checks the job status). Recruiters and admins may pause; the transition is
// domain-guarded (only recruiting -> paused).
func (s *Service) PauseJob(ctx context.Context, jobID string) error {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return err
	}
	j, err := s.jobs.FindByID(ctx, string(tid), jobID)
	if err != nil {
		return mapErr(err)
	}
	if err := j.Pause(s.clock.Now()); err != nil {
		return mapDomainErr(err)
	}
	if err := s.jobs.Save(ctx, string(tid), j); err != nil {
		return mapErr(err)
	}
	return s.publish(ctx, string(tid), j.Events())
}

// ResumeJob returns a paused job to recruiting.
func (s *Service) ResumeJob(ctx context.Context, jobID string) error {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return err
	}
	j, err := s.jobs.FindByID(ctx, string(tid), jobID)
	if err != nil {
		return mapErr(err)
	}
	if err := j.Resume(s.clock.Now()); err != nil {
		return mapDomainErr(err)
	}
	if err := s.jobs.Save(ctx, string(tid), j); err != nil {
		return mapErr(err)
	}
	return s.publish(ctx, string(tid), j.Events())
}

// CloseJob permanently closes a job. Closed jobs cannot accept applications.
func (s *Service) CloseJob(ctx context.Context, jobID string) error {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return err
	}
	j, err := s.jobs.FindByID(ctx, string(tid), jobID)
	if err != nil {
		return mapErr(err)
	}
	if err := j.Close(s.clock.Now()); err != nil {
		return mapDomainErr(err)
	}
	if err := s.jobs.Save(ctx, string(tid), j); err != nil {
		return mapErr(err)
	}
	return s.publish(ctx, string(tid), j.Events())
}

// InterviewInviteContext is the narrow read the interview-invite orchestration
// needs from Recruiting: the application's job title/rubric and the candidate's
// name/email. It is not a general query surface and is only used by the
// composition root's invite use case.
type InterviewInviteContext struct {
	ApplicationID  string
	JobID          string
	JobTitle       string
	RubricID       string
	CandidateID    string
	CandidateName  string
	CandidateEmail string
}

// InterviewInviteContext loads the application, job and candidate needed to
// compose an interview invitation. Only admins and recruiters may call it;
// another tenant's application is not found.
func (s *Service) InterviewInviteContext(ctx context.Context, applicationID string) (*InterviewInviteContext, error) {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	app, err := s.apps.FindByID(ctx, string(tid), applicationID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil, apperr.New("APPLICATION_NOT_FOUND", "application not found", 404)
		}
		return nil, mapErr(err)
	}
	job, err := s.jobs.FindByID(ctx, string(tid), app.JobID())
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil, apperr.New("JOB_NOT_FOUND", "job not found", 404)
		}
		return nil, mapErr(err)
	}
	cand, err := s.cands.FindByID(ctx, string(tid), app.CandidateID())
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return nil, apperr.New("CANDIDATE_NOT_FOUND", "candidate not found", 404)
		}
		return nil, mapErr(err)
	}
	return &InterviewInviteContext{
		ApplicationID: app.ID(), JobID: job.ID(), JobTitle: job.Title(), RubricID: job.RubricID(),
		CandidateID: cand.ID(), CandidateName: cand.Name(), CandidateEmail: cand.Email(),
	}, nil
}

func (s *Service) CreateApplication(ctx context.Context, req CreateApplicationRequest) (*ApplicationView, error) {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	job, err := s.jobs.FindByID(ctx, string(tid), req.JobID)
	if err != nil {
		return nil, mapErr(err)
	}
	// A paused job is offline and a closed job is terminal; neither may accept
	// new applications. Draft/approved jobs are still allowed so recruiters can
	// register sourced candidates before publishing (parity with the original
	// recruiting product, which allows applications on any non-closed job).
	if job.Status() == domain.JobPaused || job.Status() == domain.JobClosed {
		return nil, apperr.Conflict("job is not open for applications")
	}
	c, err := domain.NewCandidate(string(tid), req.CandidateName, req.CandidateEmail, req.CandidatePhone, req.Source, req.ResumeText, s.clock.Now())
	if err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	if err := s.cands.Save(ctx, string(tid), c); err != nil {
		return nil, mapErr(err)
	}
	a, err := domain.NewApplication(string(tid), req.JobID, c.ID(), req.Source, s.clock.Now())
	if err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	if err := s.apps.Save(ctx, string(tid), a); err != nil {
		return nil, mapErr(err)
	}
	for _, ev := range c.Events() {
		if err := s.publishOne(ctx, string(tid), ev); err != nil {
			return nil, err
		}
	}
	for _, ev := range a.Events() {
		if err := s.publishOne(ctx, string(tid), ev); err != nil {
			return nil, err
		}
	}
	c.ClearEvents()
	a.ClearEvents()
	return toApplicationView(a, c), nil
}

func (s *Service) MoveApplication(ctx context.Context, appID string, stage domain.Stage) (*ApplicationView, error) {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	a, err := s.apps.FindByID(ctx, string(tid), appID)
	if err != nil {
		return nil, mapErr(err)
	}
	if err := a.MoveTo(stage, s.clock.Now()); err != nil {
		return nil, mapDomainErr(err)
	}
	if err := s.apps.Save(ctx, string(tid), a); err != nil {
		return nil, mapErr(err)
	}
	if err := s.publish(ctx, string(tid), a.Events()); err != nil {
		return nil, err
	}
	a.ClearEvents()
	return toApplicationView(a, nil), nil
}

func (s *Service) CreateOffer(ctx context.Context, req CreateOfferRequest) (*OfferView, error) {
	p, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	a, err := s.apps.FindByID(ctx, string(tid), req.ApplicationID)
	if err != nil {
		return nil, mapErr(err)
	}
	if a.Stage() != domain.StageOffer && a.Stage() != domain.StageInterview {
		return nil, apperr.Conflict("offer requires an application in interview or offer stage")
	}
	o, err := domain.NewOffer(string(tid), req.ApplicationID, p.UserID, req.BaseSalaryFen, req.BonusMonths, req.Equity, req.StartDate, s.clock.Now())
	if err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	if err := s.offers.Save(ctx, string(tid), o); err != nil {
		return nil, mapErr(err)
	}
	if err := s.publish(ctx, string(tid), o.Events()); err != nil {
		return nil, err
	}
	o.ClearEvents()
	return toOfferView(o), nil
}

func (s *Service) SubmitOffer(ctx context.Context, offerID string) error {
	p, _, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return err
	}
	o, tid, err := s.loadOffer(ctx, offerID)
	if err != nil {
		return err
	}
	if err := o.Submit(p.UserID, s.clock.Now()); err != nil {
		return mapDomainErr(err)
	}
	if err := s.offers.Save(ctx, string(tid), o); err != nil {
		return mapErr(err)
	}
	return s.publish(ctx, string(tid), o.Events())
}

func (s *Service) ApproveOffer(ctx context.Context, offerID string) error {
	p, _, err := auth.Guard(ctx, auth.RoleAdmin)
	if err != nil {
		return err
	}
	o, tid, err := s.loadOffer(ctx, offerID)
	if err != nil {
		return err
	}
	if err := o.Approve(p.UserID, s.clock.Now()); err != nil {
		return mapDomainErr(err)
	}
	if err := s.offers.Save(ctx, string(tid), o); err != nil {
		return mapErr(err)
	}
	return s.publish(ctx, string(tid), o.Events())
}

func (s *Service) SendOffer(ctx context.Context, offerID string) error {
	_, _, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return err
	}
	o, tid, err := s.loadOffer(ctx, offerID)
	if err != nil {
		return err
	}
	if err := o.Send(s.clock.Now()); err != nil {
		return mapDomainErr(err)
	}
	if err := s.offers.Save(ctx, string(tid), o); err != nil {
		return mapErr(err)
	}
	return s.publish(ctx, string(tid), o.Events())
}

// GetApplicationForTest returns an application for verification; it is exported
// only because tests need to observe the cross-aggregate reaction. Production
// read paths belong in a dedicated query service.
func (s *Service) GetApplicationForTest(ctx context.Context, appID string) (*ApplicationView, error) {
	_, tid, err := auth.Guard(ctx)
	if err != nil {
		return nil, err
	}
	a, err := s.apps.FindByID(ctx, string(tid), appID)
	if err != nil {
		return nil, mapErr(err)
	}
	return toApplicationView(a, nil), nil
}

func (s *Service) AcceptOffer(ctx context.Context, offerID string) error {
	_, _, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return err
	}
	o, tid, err := s.loadOffer(ctx, offerID)
	if err != nil {
		return err
	}
	if err := o.Accept(s.clock.Now()); err != nil {
		return mapDomainErr(err)
	}
	if err := s.offers.Save(ctx, string(tid), o); err != nil {
		return mapErr(err)
	}
	// Cross-aggregate reaction: an accepted offer moves the application to hired.
	// In production this is a subscriber on recruiting.offer_accepted (outbox);
	// in the modular monolith it runs synchronously in the same use case.
	if err := s.hireApplicationForOffer(ctx, string(tid), o.ApplicationID()); err != nil {
		return err
	}
	return s.publish(ctx, string(tid), o.Events())
}

func (s *Service) hireApplicationForOffer(ctx context.Context, tenantID, applicationID string) error {
	app, err := s.apps.FindByID(ctx, tenantID, applicationID)
	if err != nil {
		return mapErr(err)
	}
	if app.Stage() == domain.StageHired {
		return nil
	}
	// Offer acceptance must not be used to skip the pipeline. The application
	// has to have reached the offer stage; otherwise the acceptance is rejected
	// as an illegal transition instead of silently moving the stage.
	if app.Stage() != domain.StageOffer {
		return apperr.Conflict("application must be in offer stage before an offer can be accepted")
	}
	if err := app.Hire(s.clock.Now()); err != nil {
		return mapDomainErr(err)
	}
	if err := s.apps.Save(ctx, tenantID, app); err != nil {
		return mapErr(err)
	}
	return s.publish(ctx, tenantID, app.Events())
}

func (s *Service) DeclineOffer(ctx context.Context, offerID string) error {
	_, _, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return err
	}
	o, tid, err := s.loadOffer(ctx, offerID)
	if err != nil {
		return err
	}
	if err := o.Decline(s.clock.Now()); err != nil {
		return mapDomainErr(err)
	}
	if err := s.offers.Save(ctx, string(tid), o); err != nil {
		return mapErr(err)
	}
	return s.publish(ctx, string(tid), o.Events())
}

// WithdrawOffer retracts an offer before it is accepted. A draft, pending,
// approved or sent offer may be withdrawn; accepted/declined offers are final.
func (s *Service) WithdrawOffer(ctx context.Context, offerID string) error {
	_, _, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return err
	}
	o, tid, err := s.loadOffer(ctx, offerID)
	if err != nil {
		return err
	}
	if err := o.Withdraw(s.clock.Now()); err != nil {
		return mapDomainErr(err)
	}
	if err := s.offers.Save(ctx, string(tid), o); err != nil {
		return mapErr(err)
	}
	return s.publish(ctx, string(tid), o.Events())
}

// UpdateOffer amends a draft offer (salary, bonus, equity, start date). Any
// other status rejects the edit; an updated offer must be re-submitted for
// approval.
func (s *Service) UpdateOffer(ctx context.Context, offerID string, req UpdateOfferRequest) error {
	_, _, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return err
	}
	o, tid, err := s.loadOffer(ctx, offerID)
	if err != nil {
		return err
	}
	if err := o.Update(req.BaseSalaryFen, int64(req.BonusMonths), req.Equity, req.StartDate, s.clock.Now()); err != nil {
		return mapDomainErr(err)
	}
	if err := s.offers.Save(ctx, string(tid), o); err != nil {
		return mapErr(err)
	}
	return s.publish(ctx, string(tid), o.Events())
}

func (s *Service) loadOffer(ctx context.Context, offerID string) (*domain.Offer, string, error) {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, "", err
	}
	o, err := s.offers.FindByID(ctx, string(tid), offerID)
	if err != nil {
		return nil, "", mapErr(err)
	}
	return o, string(tid), nil
}

func (s *Service) publish(ctx context.Context, tenantID string, evs []ddd.Event) error {
	if s.bus == nil {
		return nil
	}
	for _, ev := range evs {
		if err := s.publishOne(ctx, tenantID, ev); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) publishOne(ctx context.Context, tenantID string, ev ddd.Event) error {
	if s.bus == nil {
		return nil
	}
	env := events.Envelope{TenantID: tenantID, Name: ev.Name, OccurredAt: ev.OccurredAt, Payload: ev.Payload, Metadata: eventMetadata(ctx, ev.Metadata)}
	if err := s.bus.Publish(ctx, env); err != nil {
		return apperr.Internal(err)
	}
	return nil
}

// eventMetadata combines the acting principal (from the request context) with
// any event-level metadata. The audit consumer uses actor_type/actor_id to
// attribute the action after the async hop.
func eventMetadata(ctx context.Context, eventMeta map[string]string) map[string]string {
	meta := map[string]string{}
	for k, v := range eventMeta {
		meta[k] = v
	}
	for k, v := range auth.EventMetadata(ctx) {
		meta[k] = v
	}
	if len(meta) == 0 {
		return nil
	}
	return meta
}

func mapErr(err error) error {
	if errors.Is(err, domain.ErrNotFound) {
		return apperr.NotFound("resource not found")
	}
	if errors.Is(err, domain.ErrVersionConflict) {
		return apperr.Conflict("resource modified concurrently")
	}
	return apperr.Internal(err)
}

func mapDomainErr(err error) error {
	switch {
	case errors.Is(err, domain.ErrInvalidTransition):
		return apperr.Conflict(err.Error())
	case errors.Is(err, domain.ErrNotEligible):
		return apperr.Conflict(err.Error())
	case errors.Is(err, domain.ErrInvalidInput):
		return apperr.Invalid(err.Error())
	case errors.Is(err, domain.ErrOfferInvalidTransition):
		return apperr.Conflict(err.Error())
	case errors.Is(err, domain.ErrOfferNotEditable):
		return apperr.Conflict(err.Error())
	default:
		return apperr.Invalid(err.Error())
	}
}

type CreateJobRequest struct {
	Title        string
	Dept         string
	Location     string
	Headcount    int
	JD           string
	Requirements []string
	RubricID     string
}

type CreateApplicationRequest struct {
	JobID          string
	CandidateName  string
	CandidateEmail string
	CandidatePhone string
	Source         string
	ResumeText     string
}

type CreateOfferRequest struct {
	ApplicationID string
	BaseSalaryFen int64
	BonusMonths   int
	Equity        string
	StartDate     string
}

// UpdateOfferRequest amends a draft offer.
type UpdateOfferRequest struct {
	BaseSalaryFen int64
	BonusMonths   int
	Equity        string
	StartDate     string
}

type JobView struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Status   string `json:"status"`
	RubricID string `json:"rubric_id"`
}

type ApplicationView struct {
	ID          string `json:"id"`
	JobID       string `json:"job_id"`
	CandidateID string `json:"candidate_id"`
	Candidate   string `json:"candidate_name,omitempty"`
	Stage       string `json:"stage"`
}

type OfferView struct {
	ID            string `json:"id"`
	ApplicationID string `json:"application_id"`
	Status        string `json:"status"`
	BaseSalaryFen int64  `json:"base_salary_fen"`
	BonusMonths   int    `json:"bonus_months"`
}

func toJobView(j *domain.Job) *JobView {
	return &JobView{ID: j.ID(), Title: j.Title(), Status: string(j.Status()), RubricID: j.RubricID()}
}
func toApplicationView(a *domain.Application, c *domain.Candidate) *ApplicationView {
	v := &ApplicationView{ID: a.ID(), JobID: a.JobID(), CandidateID: a.CandidateID(), Stage: string(a.Stage())}
	if c != nil {
		v.Candidate = c.Name()
	}
	return v
}
func toOfferView(o *domain.Offer) *OfferView {
	return &OfferView{ID: o.ID(), ApplicationID: o.ApplicationID(), Status: string(o.Status()), BaseSalaryFen: o.BaseSalary(), BonusMonths: o.Bonus()}
}
