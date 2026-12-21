// Package postgres implements the Agent domain ports on PostgreSQL with RLS.
package postgres

import (
	"context"
	"encoding/json"
	"time"

	domain "github.com/anrror/Hiring/go/internal/agent/domain"
	pgadapter "github.com/anrror/Hiring/go/internal/platform/postgres"
)

type RunRepo struct{ db *pgadapter.DB }

func NewRunRepo(db *pgadapter.DB) *RunRepo { return &RunRepo{db: db} }

func (r *RunRepo) Save(ctx context.Context, tenantID string, run *domain.AgentRun) error {
	stepsJSON, err := json.Marshal(run.Steps())
	if err != nil {
		return err
	}
	return r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		if run.BaseVersion() <= 1 {
			_, err := q.Exec(ctx, `INSERT INTO agent_runs (id, tenant_id, kind, status, input_ref, output_ref, output_json, steps, model, provider,
				needs_approval, created_by, approved_by, rejected_by, decision_at, prompt_tokens, completion_tokens, version, created_at, updated_at)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8::jsonb,$9,$10,$11,$12,$13,$14,$15,$16,$17,1,$18,$19)
				ON CONFLICT (id) DO UPDATE SET status=EXCLUDED.status, output_ref=EXCLUDED.output_ref, output_json=EXCLUDED.output_json,
				  steps=EXCLUDED.steps, model=EXCLUDED.model, provider=EXCLUDED.provider, approved_by=EXCLUDED.approved_by,
				  rejected_by=EXCLUDED.rejected_by, decision_at=EXCLUDED.decision_at, prompt_tokens=EXCLUDED.prompt_tokens,
				  completion_tokens=EXCLUDED.completion_tokens, version=$20, updated_at=$19`,
				run.ID(), tenantID, string(run.Kind()), string(run.Status()), run.InputRef(), run.OutputRef(), run.OutputJSON(),
				string(stepsJSON), run.Model(), run.Provider(), run.NeedsApproval(), run.CreatedBy(), run.ApprovedBy(), run.RejectedBy(),
				run.DecisionAt(), run.PromptTokens(), run.CompletionTokens(), run.CreatedAt(), run.UpdatedAt(), run.Version())
			return err
		}
		tag, err := q.Exec(ctx, `UPDATE agent_runs SET status=$3, output_ref=$4, output_json=$5, steps=$6::jsonb, model=$7, provider=$8,
			approved_by=$9, rejected_by=$10, decision_at=$11, prompt_tokens=$12, completion_tokens=$13, version=$14, updated_at=$15
			WHERE id=$1 AND tenant_id=$2 AND version=$16`,
			run.ID(), tenantID, string(run.Status()), run.OutputRef(), run.OutputJSON(), string(stepsJSON), run.Model(), run.Provider(),
			run.ApprovedBy(), run.RejectedBy(), run.DecisionAt(), run.PromptTokens(), run.CompletionTokens(), run.Version(),
			run.UpdatedAt(), run.BaseVersion())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return domain.ErrVersionConflict
		}
		return nil
	})
}

func (r *RunRepo) FindByID(ctx context.Context, tenantID, id string) (*domain.AgentRun, error) {
	var out *domain.AgentRun
	err := r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		var kind, status, inputRef, outputRef, outputJSON, model, provider, createdBy, approvedBy, rejectedBy string
		var needsApproval bool
		var stepsRaw []byte
		var decisionAt *time.Time
		var promptTokens, completionTokens, version int
		var createdAt, updatedAt time.Time
		err := q.QueryRow(ctx, `SELECT kind, status, input_ref, output_ref, output_json, steps, model, provider, needs_approval,
			created_by, approved_by, rejected_by, decision_at, prompt_tokens, completion_tokens, version, created_at, updated_at
			FROM agent_runs WHERE id=$1 AND tenant_id=$2`, id, tenantID).
			Scan(&kind, &status, &inputRef, &outputRef, &outputJSON, &stepsRaw, &model, &provider, &needsApproval,
				&createdBy, &approvedBy, &rejectedBy, &decisionAt, &promptTokens, &completionTokens, &version, &createdAt, &updatedAt)
		if pgadapter.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		var steps []domain.Step
		if len(stepsRaw) > 0 {
			if err := json.Unmarshal(stepsRaw, &steps); err != nil {
				return err
			}
		}
		out = domain.Rehydrate(id, tenantID, domain.AgentKind(kind), domain.RunStatus(status), inputRef, outputRef, outputJSON, steps,
			model, provider, needsApproval, createdBy, approvedBy, rejectedBy, decisionAt, promptTokens, completionTokens, version, createdAt, updatedAt)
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

func (r *RunRepo) List(ctx context.Context, tenantID string, limit int) ([]*domain.AgentRun, error) {
	var ids []string
	err := r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		rows, err := q.Query(ctx, `SELECT id FROM agent_runs WHERE tenant_id=$1 ORDER BY created_at DESC LIMIT $2`, tenantID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	out := make([]*domain.AgentRun, 0, len(ids))
	for _, id := range ids {
		run, err := r.FindByID(ctx, tenantID, id)
		if err != nil {
			return nil, err
		}
		out = append(out, run)
	}
	return out, nil
}
