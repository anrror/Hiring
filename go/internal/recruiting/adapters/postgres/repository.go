// Package postgres implements the Recruiting domain ports on PostgreSQL with
// row-level security. Every method takes the tenant id, verifies it matches the
// transaction's tenant context (via postgres.DB.WithTenant), and relies on RLS
// for the database-side check. A row that exists for another tenant is
// indistinguishable from a missing row.
package postgres

import (
	"context"
	"strings"
	"time"

	pgadapter "github.com/anrror/Hiring/go/internal/platform/postgres"
	domain "github.com/anrror/Hiring/go/internal/recruiting/domain"
)

// Repos bundles the four recruiting repository adapters.
type Repos struct {
	Jobs     *JobRepo
	Cands    *CandidateRepo
	Apps     *ApplicationRepo
	Offers   *OfferRepo
	Consents *ConsentRepo
}

func NewRepos(db *pgadapter.DB) *Repos {
	return &Repos{Jobs: &JobRepo{db: db}, Cands: &CandidateRepo{db: db}, Apps: &ApplicationRepo{db: db}, Offers: &OfferRepo{db: db}, Consents: &ConsentRepo{db: db}}
}

// ---- Job ----

type JobRepo struct{ db *pgadapter.DB }

func (r *JobRepo) Save(ctx context.Context, tenantID string, j *domain.Job) error {
	return r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		if j.BaseVersion() <= 1 {
			_, err := q.Exec(ctx, `INSERT INTO jobs (id, tenant_id, title, dept, location, jd, requirements, headcount, status, rubric_id, created_by, version, created_at, updated_at)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
				ON CONFLICT (id) DO UPDATE SET title=EXCLUDED.title, dept=EXCLUDED.dept, location=EXCLUDED.location, jd=EXCLUDED.jd,
				  requirements=EXCLUDED.requirements, headcount=EXCLUDED.headcount, status=EXCLUDED.status, rubric_id=EXCLUDED.rubric_id,
				  version=EXCLUDED.version, updated_at=EXCLUDED.updated_at`,
				j.ID(), j.TenantID(), j.Title(), j.Dept(), j.Location(), j.JD(), nonNilStrings(j.Requirements()), j.Headcount(),
				string(j.Status()), j.RubricID(), j.CreatedBy(), j.Version(), j.CreatedAt(), j.UpdatedAt())
			return err
		}
		tag, err := q.Exec(ctx, `UPDATE jobs SET title=$3, dept=$4, location=$5, jd=$6, requirements=$7, headcount=$8,
			status=$9, rubric_id=$10, version=$11, updated_at=$12
			WHERE id=$1 AND tenant_id=$2 AND version=$13`,
			j.ID(), j.TenantID(), j.Title(), j.Dept(), j.Location(), j.JD(), nonNilStrings(j.Requirements()), j.Headcount(),
			string(j.Status()), j.RubricID(), j.Version(), j.UpdatedAt(), j.BaseVersion())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return domain.ErrVersionConflict
		}
		return nil
	})
}

func (r *JobRepo) FindByID(ctx context.Context, tenantID, id string) (*domain.Job, error) {
	var out *domain.Job
	err := r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		var title, status, createdBy string
		var dept, location, jd, rubric *string
		var reqs []string
		var headcount, version int
		var createdAt, updatedAt time.Time
		err := q.QueryRow(ctx, `SELECT title, dept, location, jd, requirements, headcount, status, rubric_id, created_by, version, created_at, updated_at
			FROM jobs WHERE id=$1 AND tenant_id=$2`, id, tenantID).Scan(
			&title, &dept, &location, &jd, &reqs, &headcount, &status, &rubric, &createdBy, &version, &createdAt, &updatedAt)
		if pgadapter.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		out = domain.RehydrateJob(id, tenantID, title, deref(dept), deref(location), deref(jd), reqs, headcount, domain.JobStatus(status), deref(rubric), createdBy, version, createdAt, updatedAt)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		return nil, domain.ErrNotFound
	}
	return out, nil
}

func (r *JobRepo) List(ctx context.Context, tenantID string, limit int) ([]*domain.Job, error) {
	var out []*domain.Job
	err := r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		rows, err := q.Query(ctx, `SELECT id, title, dept, location, jd, requirements, headcount, status, rubric_id, created_by, version, created_at, updated_at
			FROM jobs WHERE tenant_id=$1 ORDER BY created_at DESC LIMIT $2`, tenantID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, title, status, createdBy string
			var dept, location, jd, rubric *string
			var reqs []string
			var headcount, version int
			var createdAt, updatedAt time.Time
			if err := rows.Scan(&id, &title, &dept, &location, &jd, &reqs, &headcount, &status, &rubric, &createdBy, &version, &createdAt, &updatedAt); err != nil {
				return err
			}
			out = append(out, domain.RehydrateJob(id, tenantID, title, deref(dept), deref(location), deref(jd), reqs, headcount, domain.JobStatus(status), deref(rubric), createdBy, version, createdAt, updatedAt))
		}
		return rows.Err()
	})
	return out, err
}

// ListPublic returns the recruiting (publicly visible) jobs of a tenant, newest
// first. Drafts, approved-but-unpublished, paused and closed jobs are excluded
// in SQL so they can never reach the public careers surface.
func (r *JobRepo) ListPublic(ctx context.Context, tenantID string, limit int) ([]*domain.Job, error) {
	var out []*domain.Job
	err := r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		rows, err := q.Query(ctx, `SELECT id, title, dept, location, jd, requirements, headcount, status, rubric_id, created_by, version, created_at, updated_at
			FROM jobs WHERE tenant_id=$1 AND status='recruiting' ORDER BY updated_at DESC, id DESC LIMIT $2`, tenantID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, title, status, createdBy string
			var dept, location, jd, rubric *string
			var reqs []string
			var headcount, version int
			var createdAt, updatedAt time.Time
			if err := rows.Scan(&id, &title, &dept, &location, &jd, &reqs, &headcount, &status, &rubric, &createdBy, &version, &createdAt, &updatedAt); err != nil {
				return err
			}
			out = append(out, domain.RehydrateJob(id, tenantID, title, deref(dept), deref(location), deref(jd), reqs, headcount, domain.JobStatus(status), deref(rubric), createdBy, version, createdAt, updatedAt))
		}
		return rows.Err()
	})
	return out, err
}

// nonNilStrings avoids writing a SQL NULL for an empty Go slice: the schema's
// TEXT[] columns are NOT NULL. A nil slice from a domain getter means "no
// items", not "no value".
func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// ---- Candidate ----

type CandidateRepo struct{ db *pgadapter.DB }

func (r *CandidateRepo) Save(ctx context.Context, tenantID string, c *domain.Candidate) error {
	return r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		if c.BaseVersion() <= 1 {
			_, err := q.Exec(ctx, `INSERT INTO candidates (id, tenant_id, name, email, phone, source, resume_text, version, created_at, updated_at)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
				ON CONFLICT (id) DO UPDATE SET name=EXCLUDED.name, email=EXCLUDED.email, phone=EXCLUDED.phone,
				  source=EXCLUDED.source, resume_text=EXCLUDED.resume_text, version=EXCLUDED.version, updated_at=EXCLUDED.updated_at`,
				c.ID(), c.TenantID(), c.Name(), c.Email(), c.Phone(), c.Source(), c.ResumeText(), c.Version(), c.CreatedAt(), c.UpdatedAt())
			return err
		}
		tag, err := q.Exec(ctx, `UPDATE candidates SET name=$3, email=$4, phone=$5, source=$6, resume_text=$7, version=$8, updated_at=$9
			WHERE id=$1 AND tenant_id=$2 AND version=$10`,
			c.ID(), c.TenantID(), c.Name(), c.Email(), c.Phone(), c.Source(), c.ResumeText(), c.Version(), c.UpdatedAt(), c.BaseVersion())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return domain.ErrVersionConflict
		}
		return nil
	})
}

// FindByEmail returns the tenant's candidate with this email, or ErrNotFound.
// Emails are stored lowercased by the domain, so the lookup is exact on the
// normalized column value; a different tenant's candidate is invisible under
// RLS.
func (r *CandidateRepo) FindByEmail(ctx context.Context, tenantID, email string) (*domain.Candidate, error) {
	var out *domain.Candidate
	err := r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		var id, name, cemail, phone, source, resumeText string
		var version int
		var createdAt, updatedAt time.Time
		err := q.QueryRow(ctx, `SELECT id, name, email, COALESCE(phone,''), COALESCE(source,''), COALESCE(resume_text,''), version, created_at, updated_at
			FROM candidates WHERE tenant_id=$1 AND lower(email)=lower($2) ORDER BY created_at ASC LIMIT 1`, tenantID, email).
			Scan(&id, &name, &cemail, &phone, &source, &resumeText, &version, &createdAt, &updatedAt)
		if pgadapter.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		out = domain.RehydrateCandidate(id, tenantID, name, cemail, phone, source, resumeText, version, createdAt, updatedAt)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		return nil, domain.ErrNotFound
	}
	return out, nil
}

// FindByID returns the tenant's candidate by id, or ErrNotFound. A different
// tenant's candidate is invisible under RLS.
func (r *CandidateRepo) FindByID(ctx context.Context, tenantID, id string) (*domain.Candidate, error) {
	var out *domain.Candidate
	err := r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		var name, cemail, phone, source, resumeText string
		var version int
		var createdAt, updatedAt time.Time
		err := q.QueryRow(ctx, `SELECT name, email, COALESCE(phone,''), COALESCE(source,''), COALESCE(resume_text,''), version, created_at, updated_at
			FROM candidates WHERE tenant_id=$1 AND id=$2`, tenantID, id).
			Scan(&name, &cemail, &phone, &source, &resumeText, &version, &createdAt, &updatedAt)
		if pgadapter.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		out = domain.RehydrateCandidate(id, tenantID, name, cemail, phone, source, resumeText, version, createdAt, updatedAt)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		return nil, domain.ErrNotFound
	}
	return out, nil
}

// ---- Application ----

type ApplicationRepo struct{ db *pgadapter.DB }

func (r *ApplicationRepo) Save(ctx context.Context, tenantID string, a *domain.Application) error {
	return r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		if a.BaseVersion() <= 1 {
			_, err := q.Exec(ctx, `INSERT INTO applications (id, tenant_id, job_id, candidate_id, stage, source, version, created_at, updated_at)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
				ON CONFLICT (id) DO UPDATE SET stage=EXCLUDED.stage, version=EXCLUDED.version, updated_at=EXCLUDED.updated_at`,
				a.ID(), a.TenantID(), a.JobID(), a.CandidateID(), string(a.Stage()), a.Source(), a.Version(), a.CreatedAt(), a.UpdatedAt())
			return err
		}
		tag, err := q.Exec(ctx, `UPDATE applications SET stage=$3, version=$4, updated_at=$5
			WHERE id=$1 AND tenant_id=$2 AND version=$6`,
			a.ID(), a.TenantID(), string(a.Stage()), a.Version(), a.UpdatedAt(), a.BaseVersion())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return domain.ErrVersionConflict
		}
		return nil
	})
}

func (r *ApplicationRepo) FindByID(ctx context.Context, tenantID, id string) (*domain.Application, error) {
	var out *domain.Application
	err := r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		var jobID, candidateID, stage, source string
		var version int
		var createdAt, updatedAt time.Time
		err := q.QueryRow(ctx, `SELECT job_id, candidate_id, stage, source, version, created_at, updated_at
			FROM applications WHERE id=$1 AND tenant_id=$2`, id, tenantID).Scan(
			&jobID, &candidateID, &stage, &source, &version, &createdAt, &updatedAt)
		if pgadapter.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		out = domain.RehydrateApplication(id, tenantID, jobID, candidateID, domain.Stage(stage), source, version, createdAt, updatedAt)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		return nil, domain.ErrNotFound
	}
	return out, nil
}

// FindByJobCandidate returns the candidate's application for the job, or
// ErrNotFound. The (tenant_id, job_id, candidate_id) unique constraint backs
// this read; the public flow checks before writing to return a stable 409.
func (r *ApplicationRepo) FindByJobCandidate(ctx context.Context, tenantID, jobID, candidateID string) (*domain.Application, error) {
	var out *domain.Application
	err := r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		var id, stage, source string
		var version int
		var createdAt, updatedAt time.Time
		err := q.QueryRow(ctx, `SELECT id, stage, COALESCE(source,''), version, created_at, updated_at
			FROM applications WHERE tenant_id=$1 AND job_id=$2 AND candidate_id=$3`, tenantID, jobID, candidateID).
			Scan(&id, &stage, &source, &version, &createdAt, &updatedAt)
		if pgadapter.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		out = domain.RehydrateApplication(id, tenantID, jobID, candidateID, domain.Stage(stage), source, version, createdAt, updatedAt)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		return nil, domain.ErrNotFound
	}
	return out, nil
}

// ---- Public application consent ----

// ConsentRepo stores append-only public-application privacy consent records.
type ConsentRepo struct{ db *pgadapter.DB }

func (r *ConsentRepo) Save(ctx context.Context, tenantID string, c *domain.ApplicantConsent) error {
	if c == nil || c.TenantID() != tenantID {
		return domain.ErrInvalidInput
	}
	return r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO applicant_consents
			(id, tenant_id, application_id, candidate_id, text_version, status, ip, user_agent, created_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
			c.ID(), tenantID, c.ApplicationID(), c.CandidateID(), c.TextVersion(), c.Status(),
			nullText(c.IP()), nullText(c.UserAgent()), c.CreatedAt())
		if pgadapter.IsUniqueViolation(err) {
			return domain.ErrDuplicate
		}
		return err
	})
}

func nullText(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return &s
}

// ---- Offer ----

type OfferRepo struct{ db *pgadapter.DB }

func (r *OfferRepo) Save(ctx context.Context, tenantID string, o *domain.Offer) error {
	return r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		if o.BaseVersion() <= 1 {
			_, err := q.Exec(ctx, `INSERT INTO offers (id, tenant_id, application_id, status, base_salary, bonus_months, equity, start_date,
				created_by, submitted_by, approved_by, sent_at, accepted_at, declined_at, version, created_at, updated_at)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17)
				ON CONFLICT (id) DO UPDATE SET status=EXCLUDED.status, version=EXCLUDED.version, updated_at=EXCLUDED.updated_at, sent_at=EXCLUDED.sent_at,
				  accepted_at=EXCLUDED.accepted_at, declined_at=EXCLUDED.declined_at, approved_by=EXCLUDED.approved_by, submitted_by=EXCLUDED.submitted_by`,
				o.ID(), o.TenantID(), o.ApplicationID(), string(o.Status()), o.BaseSalary(), o.Bonus(), o.Equity(), o.StartDate(),
				o.CreatedBy(), o.SubmittedBy(), o.ApprovedBy(), o.SentAt(), o.AcceptedAt(), o.DeclinedAt(), o.Version(), o.CreatedAt(), o.UpdatedAt())
			return err
		}
		tag, err := q.Exec(ctx, `UPDATE offers SET status=$3, submitted_by=$4, approved_by=$5, sent_at=$6, accepted_at=$7, declined_at=$8,
			version=$9, updated_at=$10
			WHERE id=$1 AND tenant_id=$2 AND version=$11`,
			o.ID(), o.TenantID(), string(o.Status()), o.SubmittedBy(), o.ApprovedBy(), o.SentAt(), o.AcceptedAt(), o.DeclinedAt(),
			o.Version(), o.UpdatedAt(), o.BaseVersion())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return domain.ErrVersionConflict
		}
		return nil
	})
}

func (r *OfferRepo) FindByID(ctx context.Context, tenantID, id string) (*domain.Offer, error) {
	var out *domain.Offer
	err := r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		var applicationID, status, equity, startDate, createdBy, submittedBy, approvedBy string
		var baseSalary int64
		var bonus, version int
		var sentAt, acceptedAt, declinedAt *time.Time
		var createdAt, updatedAt time.Time
		err := q.QueryRow(ctx, `SELECT application_id, status, base_salary, bonus_months, equity, start_date, created_by, submitted_by, approved_by,
			sent_at, accepted_at, declined_at, version, created_at, updated_at
			FROM offers WHERE id=$1 AND tenant_id=$2`, id, tenantID).Scan(
			&applicationID, &status, &baseSalary, &bonus, &equity, &startDate, &createdBy, &submittedBy, &approvedBy,
			&sentAt, &acceptedAt, &declinedAt, &version, &createdAt, &updatedAt)
		if pgadapter.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		out = domain.RehydrateOffer(id, tenantID, applicationID, domain.OfferStatus(status), baseSalary, bonus, equity, startDate,
			createdBy, submittedBy, approvedBy, version, createdAt, updatedAt)
		out.RestoreTimes(sentAt, acceptedAt, declinedAt)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		return nil, domain.ErrNotFound
	}
	return out, nil
}
