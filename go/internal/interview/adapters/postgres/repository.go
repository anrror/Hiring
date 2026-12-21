// Package postgres implements the Interview domain ports on PostgreSQL with
// row-level security.
package postgres

import (
	"context"
	"encoding/json"
	"time"

	"github.com/anrror/Hiring/go/internal/interview/domain"
	"github.com/anrror/Hiring/go/internal/platform/postgres"
	"github.com/jackc/pgx/v5"
)

type SessionRepo struct{ db *postgres.DB }

func NewSessionRepo(db *postgres.DB) *SessionRepo { return &SessionRepo{db: db} }

type consentJSON struct {
	State       string          `json:"state"`
	Scopes      map[string]bool `json:"scopes"`
	At          *time.Time      `json:"at,omitempty"`
	TextVersion string          `json:"text_version,omitempty"`
}

func (r *SessionRepo) Save(ctx context.Context, tenantID string, s *domain.Session) error {
	consentJSONBytes, err := json.Marshal(consentJSON{State: string(s.Consent().State), Scopes: scopeMap(s.Consent().Scopes), At: ptrTime(s.Consent().At), TextVersion: s.Consent().TextVersion})
	if err != nil {
		return err
	}
	return r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q postgres.Querier) error {
		if s.BaseVersion() <= 1 {
			_, err := q.Exec(ctx, `INSERT INTO interview_sessions (id, tenant_id, title, job_id, candidate_id, interviewer, status, rubric_id, consent, observers, manual_mode, consent_token_hash, consent_token_expires_at, version, created_at, updated_at)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9::jsonb,$10,$11,$12,$13,1,$14,$15)
				ON CONFLICT (id) DO UPDATE SET title=EXCLUDED.title, status=EXCLUDED.status, rubric_id=EXCLUDED.rubric_id,
				  consent=EXCLUDED.consent, observers=EXCLUDED.observers, manual_mode=EXCLUDED.manual_mode,
				  consent_token_hash=EXCLUDED.consent_token_hash, consent_token_expires_at=EXCLUDED.consent_token_expires_at,
				  version=$16, updated_at=$15`,
				s.ID(), s.TenantID(), s.Title(), s.JobID(), s.Candidate().ID, s.Interviewer(), string(s.Status()), s.RubricID(),
				string(consentJSONBytes), s.Observers(), s.ManualMode(), nullConsentHash(s), s.ConsentTokenExpiresAt(),
				s.CreatedAt(), s.UpdatedAt(), s.Version())
			return err
		}
		tag, err := q.Exec(ctx, `UPDATE interview_sessions SET title=$3, status=$4, rubric_id=$5, consent=$6::jsonb, observers=$7,
			manual_mode=$8, consent_token_hash=$9, consent_token_expires_at=$10, version=$11, updated_at=$12
			WHERE id=$1 AND tenant_id=$2 AND version=$13`,
			s.ID(), s.TenantID(), s.Title(), string(s.Status()), s.RubricID(), string(consentJSONBytes), s.Observers(),
			s.ManualMode(), nullConsentHash(s), s.ConsentTokenExpiresAt(), s.Version(), s.UpdatedAt(), s.BaseVersion())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return domain.ErrVersionConflict
		}
		return nil
	})
}

func (r *SessionRepo) FindByID(ctx context.Context, tenantID, id string) (*domain.Session, error) {
	var out *domain.Session
	err := r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q postgres.Querier) error {
		var title, jobID, candidateID, interviewer, status, rubricID string
		var consentRaw []byte
		var observers []string
		var manualMode bool
		var consentHash *string
		var consentExpires *time.Time
		var version int
		var createdAt, updatedAt time.Time
		err := q.QueryRow(ctx, `SELECT title, job_id, candidate_id, interviewer, status, rubric_id, consent, observers, manual_mode,
			consent_token_hash, consent_token_expires_at, version, created_at, updated_at
			FROM interview_sessions WHERE id=$1 AND tenant_id=$2`, id, tenantID).Scan(
			&title, &jobID, &candidateID, &interviewer, &status, &rubricID, &consentRaw, &observers, &manualMode,
			&consentHash, &consentExpires, &version, &createdAt, &updatedAt)
		if postgres.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		var cj consentJSON
		if err := json.Unmarshal(consentRaw, &cj); err != nil {
			return err
		}
		consent := domain.NewConsent()
		consent.State = domain.ConsentState(cj.State)
		if cj.Scopes != nil {
			consent.Scopes = map[domain.ConsentScope]bool{}
			for k, v := range cj.Scopes {
				consent.Scopes[domain.ConsentScope(k)] = v
			}
		}
		if cj.At != nil {
			consent.At = *cj.At
		}
		consent.TextVersion = cj.TextVersion
		out = domain.Rehydrate(domain.RehydrateInput{
			ID: id, TenantID: tenantID, Title: title, JobID: jobID,
			Candidate:   domain.CandidateRef{TenantID: tenantID, ID: candidateID},
			Interviewer: interviewer, Status: domain.SessionStatus(status), RubricID: rubricID,
			Consent: consent, Observers: observers, ManualMode: manualMode,
			ConsentTokenHash: derefString(consentHash), ConsentTokenExpiresAt: consentExpires,
			Version: version, CreatedAt: createdAt, UpdatedAt: updatedAt,
		})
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

func (r *SessionRepo) List(ctx context.Context, tenantID string, limit int) ([]*domain.Session, error) {
	var out []*domain.Session
	err := r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q postgres.Querier) error {
		rows, err := q.Query(ctx, `SELECT id, title, job_id, candidate_id, interviewer, status, rubric_id, consent, observers, manual_mode,
			consent_token_hash, consent_token_expires_at, version, created_at, updated_at
			FROM interview_sessions WHERE tenant_id=$1 ORDER BY created_at DESC LIMIT $2`, tenantID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, title, jobID, candidateID, interviewer, status, rubricID string
			var consentRaw []byte
			var observers []string
			var manualMode bool
			var consentHash *string
			var consentExpires *time.Time
			var version int
			var createdAt, updatedAt time.Time
			if err := rows.Scan(&id, &title, &jobID, &candidateID, &interviewer, &status, &rubricID, &consentRaw, &observers, &manualMode,
				&consentHash, &consentExpires, &version, &createdAt, &updatedAt); err != nil {
				return err
			}
			var cj consentJSON
			if err := json.Unmarshal(consentRaw, &cj); err != nil {
				return err
			}
			consent := domain.NewConsent()
			consent.State = domain.ConsentState(cj.State)
			if cj.Scopes != nil {
				consent.Scopes = map[domain.ConsentScope]bool{}
				for k, v := range cj.Scopes {
					consent.Scopes[domain.ConsentScope(k)] = v
				}
			}
			if cj.At != nil {
				consent.At = *cj.At
			}
			consent.TextVersion = cj.TextVersion
			out = append(out, domain.Rehydrate(domain.RehydrateInput{
				ID: id, TenantID: tenantID, Title: title, JobID: jobID,
				Candidate:   domain.CandidateRef{TenantID: tenantID, ID: candidateID},
				Interviewer: interviewer, Status: domain.SessionStatus(status), RubricID: rubricID,
				Consent: consent, Observers: observers, ManualMode: manualMode,
				ConsentTokenHash: derefString(consentHash), ConsentTokenExpiresAt: consentExpires,
				Version: version, CreatedAt: createdAt, UpdatedAt: updatedAt,
			}))
		}
		return rows.Err()
	})
	return out, err
}

// FindByConsentTokenHash resolves a consent link before any tenant session
// exists. It runs in a transaction with only app.consent_token_hash set;
// migration 0025's consent_link_lookup policy exposes exactly the session whose
// stored hash matches, and only when app.tenant_id is empty. The result is just
// the tenant id and session id: every follow-up read/write runs inside that
// tenant's own transaction under RLS.
func (r *SessionRepo) FindByConsentTokenHash(ctx context.Context, tokenHash string) (string, string, error) {
	if tokenHash == "" {
		return "", "", domain.ErrNotFound
	}
	var tenantID, sessionID string
	err := r.db.WithTx(ctx, func(ctx context.Context, q postgres.Querier, _ pgx.Tx) error {
		if _, err := q.Exec(ctx, "SELECT set_config('app.consent_token_hash', $1, true)", tokenHash); err != nil {
			return err
		}
		var tid, sid string
		err := q.QueryRow(ctx, `SELECT tenant_id, id FROM interview_sessions WHERE consent_token_hash=$1 LIMIT 1`, tokenHash).Scan(&tid, &sid)
		if postgres.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		tenantID, sessionID = tid, sid
		return nil
	})
	if err != nil {
		return "", "", err
	}
	if tenantID == "" || sessionID == "" {
		return "", "", domain.ErrNotFound
	}
	return tenantID, sessionID, nil
}

func nullConsentHash(s *domain.Session) *string {
	if s.ConsentTokenHash() == "" {
		return nil
	}
	h := s.ConsentTokenHash()
	return &h
}

func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func scopeMap(scopes map[domain.ConsentScope]bool) map[string]bool {
	out := make(map[string]bool, len(scopes))
	for k, v := range scopes {
		out[string(k)] = v
	}
	return out
}

func ptrTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}
