// Package postgres implements the Evidence domain ports on PostgreSQL with RLS.
package postgres

import (
	"context"
	"encoding/json"
	"time"

	domain "github.com/anrror/Hiring/go/internal/evidence/domain"
	pgadapter "github.com/anrror/Hiring/go/internal/platform/postgres"
)

type EvalRepo struct{ db *pgadapter.DB }

func NewEvalRepo(db *pgadapter.DB) *EvalRepo { return &EvalRepo{db: db} }

func (r *EvalRepo) Save(ctx context.Context, tenantID string, e *domain.Evaluation) error {
	itemsJSON, err := json.Marshal(e.Items())
	if err != nil {
		return err
	}
	return r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		if e.BaseVersion() <= 1 {
			_, err := q.Exec(ctx, `INSERT INTO evaluations (id, tenant_id, session_id, rubric_id, rubric_vers, status, items, summary, submitted_by, submitted_at, version, created_at, updated_at)
				VALUES ($1,$2,$3,$4,$5,$6,$7::jsonb,$8,$9,$10,1,$11,$12)
				ON CONFLICT (id) DO UPDATE SET status=EXCLUDED.status, items=EXCLUDED.items, summary=EXCLUDED.summary,
				  submitted_by=EXCLUDED.submitted_by, submitted_at=EXCLUDED.submitted_at, version=$13, updated_at=$12`,
				e.ID(), tenantID, e.SessionID(), e.RubricID(), e.RubricVersion(), string(e.Status()), string(itemsJSON),
				e.Summary(), e.SubmittedBy(), e.SubmittedAt(), e.CreatedAt(), e.UpdatedAt(), e.Version())
			if pgadapter.IsUniqueViolation(err) {
				// uq_evaluations_tenant_session: a concurrent request created the
				// session's scorecard first. Report the business conflict, not a
				// raw constraint error.
				return domain.ErrEvaluationExists
			}
			return err
		}
		tag, err := q.Exec(ctx, `UPDATE evaluations SET status=$3, items=$4::jsonb, summary=$5, submitted_by=$6, submitted_at=$7,
			version=$8, updated_at=$9 WHERE id=$1 AND tenant_id=$2 AND version=$10`,
			e.ID(), tenantID, string(e.Status()), string(itemsJSON), e.Summary(), e.SubmittedBy(), e.SubmittedAt(),
			e.Version(), e.UpdatedAt(), e.BaseVersion())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return domain.ErrVersionConflict
		}
		return nil
	})
}

func (r *EvalRepo) FindByID(ctx context.Context, tenantID, id string) (*domain.Evaluation, error) {
	var out *domain.Evaluation
	err := r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		var sessionID, rubricID, status, summary, submittedBy string
		var rubricVers, version int
		var itemsRaw []byte
		var submittedAt *time.Time
		var createdAt, updatedAt time.Time
		err := q.QueryRow(ctx, `SELECT session_id, rubric_id, rubric_vers, status, items, summary, submitted_by, submitted_at, version, created_at, updated_at
			FROM evaluations WHERE id=$1 AND tenant_id=$2`, id, tenantID).
			Scan(&sessionID, &rubricID, &rubricVers, &status, &itemsRaw, &summary, &submittedBy, &submittedAt, &version, &createdAt, &updatedAt)
		if pgadapter.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		var items []domain.EvaluationItem
		if err := json.Unmarshal(itemsRaw, &items); err != nil {
			return err
		}
		out = domain.Rehydrate(id, tenantID, sessionID, rubricID, rubricVers, domain.EvaluationStatus(status), items, summary, submittedBy, submittedAt, version, createdAt, updatedAt)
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

// DeleteBySession removes all scorecards for a session (consent withdrawal).
// The audit chain is append-only and lives in another table, so the withdrawal
// record remains; only derived evaluation content is deleted.
func (r *EvalRepo) DeleteBySession(ctx context.Context, tenantID, sessionID string) (int, error) {
	deleted := 0
	err := r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		tag, err := q.Exec(ctx, `DELETE FROM evaluations WHERE tenant_id=$1 AND session_id=$2`, tenantID, sessionID)
		if err != nil {
			return err
		}
		deleted = int(tag.RowsAffected())
		return nil
	})
	if err != nil {
		return 0, err
	}
	return deleted, nil
}

func (r *EvalRepo) FindBySession(ctx context.Context, tenantID, sessionID string) (*domain.Evaluation, error) {
	var id string
	err := r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		err := q.QueryRow(ctx, `SELECT id FROM evaluations WHERE tenant_id=$1 AND session_id=$2 ORDER BY created_at DESC LIMIT 1`, tenantID, sessionID).Scan(&id)
		if pgadapter.IsNoRows(err) {
			return nil
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if id == "" {
		return nil, domain.ErrNotFound
	}
	return r.FindByID(ctx, tenantID, id)
}
