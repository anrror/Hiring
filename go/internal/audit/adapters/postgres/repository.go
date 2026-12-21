// Package postgres implements the audit Repository on PostgreSQL. The
// application role has only SELECT/INSERT on audit_logs (see migration 0001);
// this adapter never issues UPDATE or DELETE.
package postgres

import (
	"context"
	"encoding/json"
	"time"

	domain "github.com/anrror/Hiring/go/internal/audit/domain"
	pgadapter "github.com/anrror/Hiring/go/internal/platform/postgres"
)

type Repo struct{ db *pgadapter.DB }

func NewRepo(db *pgadapter.DB) *Repo { return &Repo{db: db} }

// WithChain runs fn inside a tenant transaction holding a per-tenant advisory
// lock. LastHash and Append reuse the transaction from ctx, so the chain cannot
// fork across replicas. If ctx already carries a tenant transaction (the HTTP
// UnitOfWork), the lock is held until that request commits.
func (r *Repo) WithChain(ctx context.Context, tenantID string, fn func(ctx context.Context) error) error {
	return r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		if _, err := q.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('audit_chain:' || $1))`, tenantID); err != nil {
			return err
		}
		return fn(ctx)
	})
}

func (r *Repo) Append(ctx context.Context, tenantID string, entry domain.Entry) error {
	meta, err := json.Marshal(entry.Metadata)
	if err != nil {
		return err
	}
	return r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO audit_logs (id, tenant_id, actor_type, actor_id, action, entity_type, entity_id, metadata, prev_hash, hash, occurred_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8::jsonb,$9,$10,$11)`,
			entry.ID, entry.TenantID, string(entry.ActorType), entry.ActorID, entry.Action, entry.EntityType, entry.EntityID,
			string(meta), entry.PrevHash, entry.Hash, entry.OccurredAt)
		return err
	})
}

func (r *Repo) List(ctx context.Context, tenantID string, limit int) ([]domain.Entry, error) {
	var out []domain.Entry
	err := r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		rows, err := q.Query(ctx, `SELECT id, tenant_id, actor_type, actor_id, action, entity_type, entity_id, metadata, prev_hash, hash, occurred_at
			FROM audit_logs WHERE tenant_id=$1 ORDER BY seq DESC LIMIT $2`, tenantID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e domain.Entry
			var actorType, action, entityType, entityID, prev, hash string
			var actorID *string
			var metaRaw []byte
			var occurred time.Time
			if err := rows.Scan(&e.ID, &e.TenantID, &actorType, &actorID, &action, &entityType, &entityID, &metaRaw, &prev, &hash, &occurred); err != nil {
				return err
			}
			e.ActorType = domain.ActorType(actorType)
			if actorID != nil {
				e.ActorID = *actorID
			}
			e.Action = action
			e.EntityType = entityType
			e.EntityID = entityID
			e.PrevHash = prev
			e.Hash = hash
			e.OccurredAt = occurred
			e.Metadata = map[string]any{}
			if len(metaRaw) > 0 {
				_ = json.Unmarshal(metaRaw, &e.Metadata)
			}
			out = append(out, e)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	// The service expects the window in insertion order (oldest first) so chain
	// verification works. The query returns newest first for operators; reverse.
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}

func (r *Repo) LastHash(ctx context.Context, tenantID string) (string, error) {
	var hash string
	err := r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		err := q.QueryRow(ctx, `SELECT hash FROM audit_logs WHERE tenant_id=$1 ORDER BY seq DESC LIMIT 1`, tenantID).Scan(&hash)
		if pgadapter.IsNoRows(err) {
			return nil
		}
		return err
	})
	return hash, err
}
