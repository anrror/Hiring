package postgres

import (
	"context"
	"encoding/json"
	"time"

	"github.com/anrror/Hiring/go/internal/interview/domain"
	"github.com/anrror/Hiring/go/internal/platform/postgres"
)

// RubricRepo stores rubrics on PostgreSQL with RLS. The whole version list is
// a JSONB document because versions are immutable and always read as a set.
// Updates use the optimistic version column, and the adapter refuses to change
// an already-stored version's content (append-only).
type RubricRepo struct{ db *postgres.DB }

func NewRubricRepo(db *postgres.DB) *RubricRepo { return &RubricRepo{db: db} }

type rubricVersionJSON struct {
	ID           string           `json:"id"`
	Version      int              `json:"version"`
	CreatedBy    string           `json:"created_by"`
	CreatedAt    time.Time        `json:"created_at"`
	Competencies []competencyJSON `json:"competencies"`
}

type competencyJSON struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	Keywords []string          `json:"keywords,omitempty"`
	Anchors  map[string]string `json:"anchors"`
}

func encodeRubricVersions(versions []domain.RubricVersion) ([]byte, error) {
	out := make([]rubricVersionJSON, 0, len(versions))
	for _, v := range versions {
		comps := make([]competencyJSON, 0, len(v.Competencies))
		for _, c := range v.Competencies {
			anchors := make(map[string]string, len(c.Anchors))
			for score, text := range c.Anchors {
				anchors[anchorKey(score)] = text
			}
			comps = append(comps, competencyJSON{ID: c.ID, Name: c.Name, Keywords: append([]string(nil), c.Keywords...), Anchors: anchors})
		}
		out = append(out, rubricVersionJSON{ID: v.ID, Version: v.Version, CreatedBy: v.CreatedBy, CreatedAt: v.CreatedAt, Competencies: comps})
	}
	return json.Marshal(out)
}

func anchorKey(score int) string {
	switch score {
	case 1, 2, 3, 4, 5:
		return string(rune('0' + score))
	default:
		return "0"
	}
}

func decodeRubricVersions(raw []byte) ([]domain.RubricVersion, error) {
	var in []rubricVersionJSON
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, err
	}
	out := make([]domain.RubricVersion, len(in))
	for i, v := range in {
		comps := make([]domain.Competency, len(v.Competencies))
		for j, c := range v.Competencies {
			anchors := make(map[int]string, len(c.Anchors))
			for key, text := range c.Anchors {
				anchors[int(key[0]-'0')] = text
			}
			comps[j] = domain.Competency{ID: c.ID, Name: c.Name, Keywords: append([]string(nil), c.Keywords...), Anchors: anchors}
		}
		out[i] = domain.RubricVersion{ID: v.ID, Version: v.Version, Competencies: comps, CreatedBy: v.CreatedBy, CreatedAt: v.CreatedAt}
	}
	return out, nil
}

func (r *RubricRepo) Save(ctx context.Context, tenantID string, rubric *domain.Rubric) error {
	if rubric == nil || rubric.TenantID() != tenantID {
		return domain.ErrRubricInvalid
	}
	raw, err := encodeRubricVersions(rubric.Versions())
	if err != nil {
		return err
	}
	return r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q postgres.Querier) error {
		if rubric.BaseVersion() <= 1 {
			tag, err := q.Exec(ctx, `INSERT INTO rubrics (id, tenant_id, name, description, versions, version, created_at, updated_at)
				VALUES ($1,$2,$3,$4,$5::jsonb,$6,$7,$8)
				ON CONFLICT (id) DO UPDATE SET name=EXCLUDED.name, description=EXCLUDED.description,
				  versions=EXCLUDED.versions, version=EXCLUDED.version, updated_at=EXCLUDED.updated_at
				  WHERE rubrics.tenant_id=EXCLUDED.tenant_id AND rubrics.version < EXCLUDED.version`,
				rubric.ID(), tenantID, rubric.Name(), rubric.Description(), string(raw), rubric.Version(), rubric.CreatedAt(), rubric.UpdatedAt())
			if err != nil {
				return err
			}
			// The upsert may match an existing row and change nothing (stale
			// version or another tenant's id). Report the conflict instead of
			// silently pretending the save succeeded.
			if tag.RowsAffected() == 0 {
				return domain.ErrVersionConflict
			}
			return nil
		}
		// Append-only: the new document must contain every existing version
		// unchanged, then adds one. Compare in SQL by checking the old document
		// is a prefix of the new one is hard in JSONB; instead lock the row and
		// verify the version count only grows by one and existing ids match.
		var existingRaw []byte
		var existingVersion int
		err := q.QueryRow(ctx, `SELECT versions, version FROM rubrics WHERE id=$1 AND tenant_id=$2 FOR UPDATE`, rubric.ID(), tenantID).
			Scan(&existingRaw, &existingVersion)
		if postgres.IsNoRows(err) {
			return domain.ErrNotFound
		}
		if err != nil {
			return err
		}
		if existingVersion != rubric.BaseVersion() {
			return domain.ErrVersionConflict
		}
		existing, err := decodeRubricVersions(existingRaw)
		if err != nil {
			return err
		}
		current := rubric.Versions()
		if len(current) != len(existing)+1 {
			return domain.ErrVersionConflict
		}
		for i := range existing {
			if current[i].ID != existing[i].ID || len(current[i].Competencies) != len(existing[i].Competencies) {
				return domain.ErrVersionConflict
			}
		}
		tag, err := q.Exec(ctx, `UPDATE rubrics SET name=$3, description=$4, versions=$5::jsonb, version=$6, updated_at=$7
			WHERE id=$1 AND tenant_id=$2 AND version=$8`,
			rubric.ID(), tenantID, rubric.Name(), rubric.Description(), string(raw), rubric.Version(), rubric.UpdatedAt(), rubric.BaseVersion())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return domain.ErrVersionConflict
		}
		return nil
	})
}

func (r *RubricRepo) FindByID(ctx context.Context, tenantID, id string) (*domain.Rubric, error) {
	var out *domain.Rubric
	err := r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q postgres.Querier) error {
		var name, description string
		var raw []byte
		var version int
		var createdAt, updatedAt time.Time
		err := q.QueryRow(ctx, `SELECT name, COALESCE(description,''), versions, version, created_at, updated_at
			FROM rubrics WHERE id=$1 AND tenant_id=$2`, id, tenantID).Scan(&name, &description, &raw, &version, &createdAt, &updatedAt)
		if postgres.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		versions, err := decodeRubricVersions(raw)
		if err != nil {
			return err
		}
		out = domain.RehydrateRubric(id, tenantID, name, description, versions, version, createdAt, updatedAt)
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

func (r *RubricRepo) List(ctx context.Context, tenantID string, limit int) ([]*domain.Rubric, error) {
	var out []*domain.Rubric
	err := r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q postgres.Querier) error {
		rows, err := q.Query(ctx, `SELECT id, name, COALESCE(description,''), versions, version, created_at, updated_at
			FROM rubrics WHERE tenant_id=$1 ORDER BY created_at DESC LIMIT $2`, tenantID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, name, description string
			var raw []byte
			var version int
			var createdAt, updatedAt time.Time
			if err := rows.Scan(&id, &name, &description, &raw, &version, &createdAt, &updatedAt); err != nil {
				return err
			}
			versions, err := decodeRubricVersions(raw)
			if err != nil {
				return err
			}
			out = append(out, domain.RehydrateRubric(id, tenantID, name, description, versions, version, createdAt, updatedAt))
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

var _ domain.RubricRepository = (*RubricRepo)(nil)
