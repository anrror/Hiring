// Package domain is the Recruiting bounded context: jobs, postings, channels,
// candidates, applications and offers. It has no infrastructure imports.
package domain

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anrror/Hiring/go/internal/platform/ddd"
	"github.com/anrror/Hiring/go/internal/platform/idgen"
)

// Domain errors.
var (
	ErrInvalidTransition = errors.New("recruiting: invalid transition")
	ErrInvalidInput      = errors.New("recruiting: invalid input")
	ErrDuplicate         = errors.New("recruiting: duplicate")
	ErrNotEligible       = errors.New("recruiting: not eligible")
)

// JobStatus is the job publication lifecycle.
type JobStatus string

const (
	JobDraft      JobStatus = "draft"
	JobPending    JobStatus = "pending_approval"
	JobApproved   JobStatus = "approved"
	JobRecruiting JobStatus = "recruiting"
	JobPaused     JobStatus = "paused"
	JobClosed     JobStatus = "closed"
)

// Job is the aggregate root for a requisition and its publication state.
type Job struct {
	ddd.Aggregate
	id           string
	tenantID     string
	title        string
	dept         string
	location     string
	headcount    int
	salaryMin    int64
	salaryMax    int64
	jd           string
	requirements []string
	status       JobStatus
	rubricID     string
	createdBy    string
	createdAt    time.Time
	updatedAt    time.Time
}

// NewJob creates a draft job. Publication is a separate, approved transition.
func NewJob(tenantID, title, dept, location string, headcount int, jd string, requirements []string, rubricID, createdBy string, now time.Time) (*Job, error) {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(createdBy) == "" {
		return nil, fmt.Errorf("%w: tenant and creator required", ErrInvalidInput)
	}
	if strings.TrimSpace(title) == "" || len(title) > 200 {
		return nil, fmt.Errorf("%w: title required", ErrInvalidInput)
	}
	if headcount < 1 || headcount > 1000 {
		return nil, fmt.Errorf("%w: headcount must be 1..1000", ErrInvalidInput)
	}
	cleanReqs := make([]string, 0, len(requirements))
	for _, r := range requirements {
		if s := strings.TrimSpace(r); s != "" {
			cleanReqs = append(cleanReqs, s)
		}
	}
	j := &Job{Aggregate: ddd.NewAggregate(), id: idgen.New("job"), tenantID: tenantID,
		title: strings.TrimSpace(title), dept: dept, location: location, headcount: headcount,
		jd: jd, requirements: cleanReqs, status: JobDraft, rubricID: rubricID,
		createdBy: createdBy, createdAt: now, updatedAt: now}
	j.Raise("recruiting.job_created", now, map[string]any{"job_id": j.id})
	return j, nil
}

func RehydrateJob(id, tenantID, title, dept, location, jd string, requirements []string, headcount int, status JobStatus, rubricID, createdBy string, version int, createdAt, updatedAt time.Time) *Job {
	j := &Job{Aggregate: ddd.NewAggregate(), id: id, tenantID: tenantID, title: title, dept: dept, location: location,
		jd: jd, requirements: append([]string(nil), requirements...), headcount: headcount,
		status: status, rubricID: rubricID, createdBy: createdBy, createdAt: createdAt, updatedAt: updatedAt}
	j.Restore(version)
	return j
}

func (j *Job) ID() string             { return j.id }
func (j *Job) TenantID() string       { return j.tenantID }
func (j *Job) Title() string          { return j.title }
func (j *Job) Dept() string           { return j.dept }
func (j *Job) Location() string       { return j.location }
func (j *Job) JD() string             { return j.jd }
func (j *Job) Status() JobStatus      { return j.status }
func (j *Job) Headcount() int         { return j.headcount }
func (j *Job) RubricID() string       { return j.rubricID }
func (j *Job) CreatedBy() string      { return j.createdBy }
func (j *Job) CreatedAt() time.Time   { return j.createdAt }
func (j *Job) UpdatedAt() time.Time   { return j.updatedAt }
func (j *Job) Requirements() []string { return append([]string(nil), j.requirements...) }

// SubmitForApproval moves draft -> pending_approval.
func (j *Job) SubmitForApproval(now time.Time) error {
	if j.status != JobDraft {
		return ErrInvalidTransition
	}
	j.status = JobPending
	j.updatedAt = now
	j.Raise("recruiting.job_submitted", now, map[string]any{"job_id": j.id})
	return nil
}

// Approve moves pending_approval -> approved. Approval is an explicit human
// decision; a job can never jump from draft to recruiting.
func (j *Job) Approve(approver string, now time.Time) error {
	if j.status != JobPending {
		return ErrInvalidTransition
	}
	if strings.TrimSpace(approver) == "" {
		return fmt.Errorf("%w: approver required", ErrInvalidInput)
	}
	j.status = JobApproved
	j.updatedAt = now
	j.Raise("recruiting.job_approved", now, map[string]any{"job_id": j.id, "approver": approver})
	return nil
}

// Publish opens the job for applications. Only approved jobs may publish.
func (j *Job) Publish(now time.Time) error {
	if j.status != JobApproved {
		return ErrInvalidTransition
	}
	if strings.TrimSpace(j.rubricID) == "" {
		return fmt.Errorf("%w: rubric required before publishing", ErrNotEligible)
	}
	if strings.TrimSpace(j.jd) == "" {
		return fmt.Errorf("%w: job description required before publishing", ErrNotEligible)
	}
	j.status = JobRecruiting
	j.updatedAt = now
	j.Raise("recruiting.job_published", now, map[string]any{"job_id": j.id})
	return nil
}

func (j *Job) Pause(now time.Time) error {
	if j.status != JobRecruiting {
		return ErrInvalidTransition
	}
	j.status = JobPaused
	j.updatedAt = now
	j.Raise("recruiting.job_paused", now, map[string]any{"job_id": j.id})
	return nil
}

func (j *Job) Resume(now time.Time) error {
	if j.status != JobPaused {
		return ErrInvalidTransition
	}
	j.status = JobRecruiting
	j.updatedAt = now
	j.Raise("recruiting.job_resumed", now, map[string]any{"job_id": j.id})
	return nil
}

func (j *Job) Close(now time.Time) error {
	if j.status == JobClosed {
		return ErrInvalidTransition
	}
	j.status = JobClosed
	j.updatedAt = now
	j.Raise("recruiting.job_closed", now, map[string]any{"job_id": j.id})
	return nil
}

// Candidate is the aggregate root for a person who applied or was sourced.
// Candidate PII is tenant-scoped and never shared across tenants.
type Candidate struct {
	ddd.Aggregate
	id         string
	tenantID   string
	name       string
	email      string
	phone      string
	source     string
	resumeText string
	createdAt  time.Time
	updatedAt  time.Time
}

func NewCandidate(tenantID, name, email, phone, source, resumeText string, now time.Time) (*Candidate, error) {
	if strings.TrimSpace(tenantID) == "" {
		return nil, fmt.Errorf("%w: tenant required", ErrInvalidInput)
	}
	if strings.TrimSpace(name) == "" || len(name) > 200 {
		return nil, fmt.Errorf("%w: candidate name required", ErrInvalidInput)
	}
	c := &Candidate{Aggregate: ddd.NewAggregate(), id: idgen.New("cand"), tenantID: tenantID,
		name: strings.TrimSpace(name), email: strings.ToLower(strings.TrimSpace(email)), phone: phone,
		source: source, resumeText: resumeText, createdAt: now, updatedAt: now}
	c.Raise("recruiting.candidate_created", now, map[string]any{"candidate_id": c.id})
	return c, nil
}

func RehydrateCandidate(id, tenantID, name, email, phone, source, resumeText string, version int, createdAt, updatedAt time.Time) *Candidate {
	c := &Candidate{Aggregate: ddd.NewAggregate(), id: id, tenantID: tenantID, name: name, email: email, phone: phone,
		source: source, resumeText: resumeText, createdAt: createdAt, updatedAt: updatedAt}
	c.Restore(version)
	return c
}

func (c *Candidate) ID() string           { return c.id }
func (c *Candidate) TenantID() string     { return c.tenantID }
func (c *Candidate) Name() string         { return c.name }
func (c *Candidate) Email() string        { return c.email }
func (c *Candidate) Phone() string        { return c.phone }
func (c *Candidate) Source() string       { return c.source }
func (c *Candidate) ResumeText() string   { return c.resumeText }
func (c *Candidate) CreatedAt() time.Time { return c.createdAt }
func (c *Candidate) UpdatedAt() time.Time { return c.updatedAt }

// Stage is an application pipeline stage.
type Stage string

const (
	StageNew       Stage = "new"
	StageScreening Stage = "screening"
	StageInterview Stage = "interview"
	StageOffer     Stage = "offer"
	StageHired     Stage = "hired"
	StageRejected  Stage = "rejected"
)

// Application links a candidate to a job. It is the aggregate root for the
// pipeline stage and is the entry point for AI screening and interview flows.
type Application struct {
	ddd.Aggregate
	id          string
	tenantID    string
	jobID       string
	candidateID string
	stage       Stage
	source      string
	createdAt   time.Time
	updatedAt   time.Time
}

func NewApplication(tenantID, jobID, candidateID, source string, now time.Time) (*Application, error) {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(jobID) == "" || strings.TrimSpace(candidateID) == "" {
		return nil, fmt.Errorf("%w: tenant, job and candidate required", ErrInvalidInput)
	}
	a := &Application{Aggregate: ddd.NewAggregate(), id: idgen.New("app"), tenantID: tenantID,
		jobID: jobID, candidateID: candidateID, stage: StageNew, source: source, createdAt: now, updatedAt: now}
	a.Raise("recruiting.application_submitted", now, map[string]any{"application_id": a.id, "job_id": jobID, "candidate_id": candidateID})
	return a, nil
}

// NewPublicApplication creates an application submitted through the public
// careers page. The candidate accepted the public privacy notice before
// submission; the accepted notice version is part of the event. It emits a
// single recruiting.application_public_submitted event attributed to the
// candidate (the submission is the candidate's act, not a recruiter's).
func NewPublicApplication(tenantID, jobID, candidateID, source, consentTextVersion string, now time.Time) (*Application, error) {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(jobID) == "" || strings.TrimSpace(candidateID) == "" {
		return nil, fmt.Errorf("%w: tenant, job and candidate required", ErrInvalidInput)
	}
	if strings.TrimSpace(consentTextVersion) == "" {
		return nil, fmt.Errorf("%w: consent text version required", ErrInvalidInput)
	}
	a := &Application{Aggregate: ddd.NewAggregate(), id: idgen.New("app"), tenantID: tenantID,
		jobID: jobID, candidateID: candidateID, stage: StageNew, source: source, createdAt: now, updatedAt: now}
	a.RaiseWithMeta("recruiting.application_public_submitted", now,
		map[string]any{"application_id": a.id, "job_id": jobID, "candidate_id": candidateID, "consent_text_version": consentTextVersion},
		map[string]string{"actor_type": "candidate", "actor_id": candidateID})
	return a, nil
}

// ApplicantConsent records that a candidate accepted the public privacy notice
// before their application was stored. It is an immutable fact: there is no
// mutator and no status other than granted. Withdrawing a public application's
// consent is a separate candidate request handled through the tenant.
type ApplicantConsent struct {
	id            string
	tenantID      string
	applicationID string
	candidateID   string
	textVersion   string
	ip            string
	userAgent     string
	status        string
	createdAt     time.Time
}

const (
	applicantConsentStatusGranted = "granted"
	maxUserAgentLen               = 300
	maxIPLen                      = 64
	maxConsentVersionLen          = 32
)

// NewApplicantConsent validates and creates a consent record. Consent must be
// explicit; no other action is ever interpreted as consent.
func NewApplicantConsent(tenantID, applicationID, candidateID, textVersion, ip, userAgent string, now time.Time) (*ApplicantConsent, error) {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(applicationID) == "" || strings.TrimSpace(candidateID) == "" {
		return nil, fmt.Errorf("%w: tenant, application and candidate required", ErrInvalidInput)
	}
	textVersion = strings.TrimSpace(textVersion)
	if textVersion == "" || len(textVersion) > maxConsentVersionLen {
		return nil, fmt.Errorf("%w: consent text version required", ErrInvalidInput)
	}
	userAgent = strings.TrimSpace(userAgent)
	if len(userAgent) > maxUserAgentLen {
		userAgent = userAgent[:maxUserAgentLen]
	}
	ip = strings.TrimSpace(ip)
	if len(ip) > maxIPLen {
		ip = ip[:maxIPLen]
	}
	return &ApplicantConsent{id: idgen.New("ac"), tenantID: tenantID, applicationID: applicationID,
		candidateID: candidateID, textVersion: textVersion, ip: ip, userAgent: userAgent,
		status: applicantConsentStatusGranted, createdAt: now}, nil
}

func (c *ApplicantConsent) ID() string            { return c.id }
func (c *ApplicantConsent) TenantID() string      { return c.tenantID }
func (c *ApplicantConsent) ApplicationID() string { return c.applicationID }
func (c *ApplicantConsent) CandidateID() string   { return c.candidateID }
func (c *ApplicantConsent) TextVersion() string   { return c.textVersion }
func (c *ApplicantConsent) IP() string            { return c.ip }
func (c *ApplicantConsent) UserAgent() string     { return c.userAgent }
func (c *ApplicantConsent) Status() string        { return c.status }
func (c *ApplicantConsent) CreatedAt() time.Time  { return c.createdAt }

func RehydrateApplication(id, tenantID, jobID, candidateID string, stage Stage, source string, version int, createdAt, updatedAt time.Time) *Application {
	a := &Application{Aggregate: ddd.NewAggregate(), id: id, tenantID: tenantID, jobID: jobID, candidateID: candidateID, stage: stage,
		source: source, createdAt: createdAt, updatedAt: updatedAt}
	a.Restore(version)
	return a
}

func (a *Application) ID() string           { return a.id }
func (a *Application) TenantID() string     { return a.tenantID }
func (a *Application) JobID() string        { return a.jobID }
func (a *Application) CandidateID() string  { return a.candidateID }
func (a *Application) Stage() Stage         { return a.stage }
func (a *Application) Source() string       { return a.source }
func (a *Application) CreatedAt() time.Time { return a.createdAt }
func (a *Application) UpdatedAt() time.Time { return a.updatedAt }

// MoveTo validates the pipeline transition graph. Rejected and hired are
// terminal; AI may suggest a stage but only a human use case performs it.
func (a *Application) MoveTo(next Stage, now time.Time) error {
	allowed := map[Stage][]Stage{
		StageNew:       {StageScreening, StageRejected},
		StageScreening: {StageInterview, StageRejected},
		StageInterview: {StageOffer, StageRejected},
		StageOffer:     {StageHired, StageRejected},
		StageHired:     {},
		StageRejected:  {},
	}
	ok := false
	for _, s := range allowed[a.stage] {
		if s == next {
			ok = true
			break
		}
	}
	if !ok {
		return ErrInvalidTransition
	}
	a.stage = next
	a.updatedAt = now
	a.Raise("recruiting.application_stage_changed", now, map[string]any{"application_id": a.id, "stage": string(next)})
	return nil
}

// MoveToOffer is used by the Offer acceptance flow.
func (a *Application) MoveToOffer(now time.Time) error {
	if a.stage != StageInterview {
		return ErrInvalidTransition
	}
	a.stage = StageOffer
	a.updatedAt = now
	a.Raise("recruiting.application_stage_changed", now, map[string]any{"application_id": a.id, "stage": string(StageOffer)})
	return nil
}

// Hire is called only when an offer has been accepted. It is not reachable from
// AI actions; only the offer acceptance use case may call it.
func (a *Application) Hire(now time.Time) error {
	if a.stage != StageOffer {
		return ErrInvalidTransition
	}
	a.stage = StageHired
	a.updatedAt = now
	a.Raise("recruiting.application_hired", now, map[string]any{"application_id": a.id})
	return nil
}
