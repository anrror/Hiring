// Package postgres implements the Hiring Memory repository on PostgreSQL with
// tenant RLS.
package postgres

import (
	"context"
	"time"

	domain "github.com/anrror/Hiring/go/internal/memory/domain"
	pgadapter "github.com/anrror/Hiring/go/internal/platform/postgres"
)

type Store struct{ db *pgadapter.DB }

func NewStore(db *pgadapter.DB) *Store { return &Store{db: db} }

// Save inserts a new entry or updates an existing one with optimistic locking.
// The row is written inside a tenant transaction so RLS enforces the tenant.
func (s *Store) Save(ctx context.Context, tenantID string, m *domain.Memory) error {
	if m == nil || m.TenantID() != tenantID {
		return domain.ErrInvalidInput
	}
	return s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		tag, err := q.Exec(ctx, `INSERT INTO hiring_memory
			(id, tenant_id, kind, title, content, source_type, source_id, active, created_by, version, created_at, updated_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
			ON CONFLICT (id) DO UPDATE SET title=EXCLUDED.title, content=EXCLUDED.content, active=EXCLUDED.active,
			  version=EXCLUDED.version, updated_at=EXCLUDED.updated_at
			  WHERE hiring_memory.tenant_id=EXCLUDED.tenant_id AND hiring_memory.version=$13`,
			m.ID(), tenantID, string(m.Kind()), m.Title(), m.Content(), nullable(m.SourceType()), nullable(m.SourceID()),
			m.Active(), nullable(m.CreatedBy()), m.Version(), m.CreatedAt(), m.UpdatedAt(), m.BaseVersion())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			// Either the row belongs to another tenant (RLS hides it, so the
			// insert can conflict on the global primary key without being
			// updatable) or its persisted version does not match the
			// aggregate's base version. Both are reported as a conflict so no
			// caller mistake silently overwrites another writer's entry.
			return domain.ErrVersionConflict
		}
		return nil
	})
}

func (s *Store) FindByID(ctx context.Context, tenantID, id string) (*domain.Memory, error) {
	var out *domain.Memory
	err := s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		var kind, title, content string
		var sourceType, sourceID, createdBy *string
		var active bool
		var version int
		var createdAt, updatedAt time.Time
		err := q.QueryRow(ctx, `SELECT kind, title, content, source_type, source_id, active, created_by, version, created_at, updated_at
			FROM hiring_memory WHERE id=$1 AND tenant_id=$2`, id, tenantID).
			Scan(&kind, &title, &content, &sourceType, &sourceID, &active, &createdBy, &version, &createdAt, &updatedAt)
		if pgadapter.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		out = domain.Rehydrate(id, tenantID, domain.Kind(kind), title, content, deref(sourceType), deref(sourceID),
			active, deref(createdBy), version, createdAt, updatedAt)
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

func (s *Store) List(ctx context.Context, tenantID string, limit int) ([]*domain.Memory, error) {
	return s.list(ctx, tenantID, limit, false)
}

func (s *Store) ListActive(ctx context.Context, tenantID string, limit int) ([]*domain.Memory, error) {
	return s.list(ctx, tenantID, limit, true)
}

func (s *Store) list(ctx context.Context, tenantID string, limit int, activeOnly bool) ([]*domain.Memory, error) {
	var out []*domain.Memory
	err := s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		query := `SELECT id, kind, title, content, source_type, source_id, active, created_by, version, created_at, updated_at
			FROM hiring_memory WHERE tenant_id=$1`
		order := ` ORDER BY created_at DESC, id DESC LIMIT $2`
		if activeOnly {
			query += " AND active = TRUE"
			order = ` ORDER BY created_at ASC, id ASC LIMIT $2`
		}
		rows, err := q.Query(ctx, query+order, tenantID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, kind, title, content string
			var sourceType, sourceID, createdBy *string
			var active bool
			var version int
			var createdAt, updatedAt time.Time
			if err := rows.Scan(&id, &kind, &title, &content, &sourceType, &sourceID, &active, &createdBy, &version, &createdAt, &updatedAt); err != nil {
				return err
			}
			out = append(out, domain.Rehydrate(id, tenantID, domain.Kind(kind), title, content, deref(sourceType), deref(sourceID),
				active, deref(createdBy), version, createdAt, updatedAt))
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
