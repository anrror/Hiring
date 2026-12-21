// Package postgres implements the tenant control-plane repository.
//
// The tenants table has FORCE RLS with two policies (migration 0012):
//   - tenant_self: a tenant row is visible when app.tenant_id equals its id;
//   - tenant_platform_admin: SELECT for control-plane reads when the transaction
//     setting app.platform_admin is 'true'.
//
// Platform reads run in DB.WithPlatform; writes (create/transition) run in the
// tenant's own transaction so the write remains bound by tenant_self. A new
// tenant is inserted in a transaction whose app.tenant_id is the new id, which
// satisfies the WITH CHECK. The platform admin service is the only caller and
// always checks auth.PlatformGuard first.
package postgres

import (
	"context"
	"strings"

	pgadapter "github.com/anrror/Hiring/go/internal/platform/postgres"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
	tenantapp "github.com/anrror/Hiring/go/internal/tenant/application"
	"github.com/jackc/pgx/v5"
)

type Repo struct{ db *pgadapter.DB }

func NewRepo(db *pgadapter.DB) *Repo { return &Repo{db: db} }

var _ tenant.Repository = (*Repo)(nil)

// Save inserts (Version 0) or updates (Version > 0) a tenant. Updates use
// compare-and-set on updated_at/version and return ErrVersionConflict when a
// concurrent change wins.
func (s *Repo) Save(ctx context.Context, loaded tenant.Loaded) error {
	t := loaded.Tenant
	return s.db.WithTenant(ctx, t.ID(), func(ctx context.Context, q pgadapter.Querier) error {
		if loaded.Version == 0 {
			var version int
			err := q.QueryRow(ctx, `INSERT INTO tenants (id, slug, name, status, isolation, region, home_cell, key_ref)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING version`,
				t.ID(), t.Slug(), t.Name(), string(t.Status()), string(t.Isolation()), t.Region(),
				nullString(t.HomeCell()), nullString(t.KeyRef())).Scan(&version)
			if pgadapter.IsUniqueViolation(err) {
				return tenant.ErrSlugExists
			}
			return err
		}
		tag, err := q.Exec(ctx, `UPDATE tenants SET name=$3, status=$4, isolation=$5, region=$6, home_cell=$7, key_ref=$8, updated_at=now(), version=version+1
			WHERE id=$1 AND slug=$2 AND version=$9`,
			t.ID(), t.Slug(), t.Name(), string(t.Status()), string(t.Isolation()), t.Region(),
			nullString(t.HomeCell()), nullString(t.KeyRef()), loaded.Version)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return tenant.ErrVersionConflict
		}
		return nil
	})
}

// TenantStatus reports a tenant's lifecycle status for the Identity service's
// access check. It reads inside that tenant's transaction: the caller already
// possesses the tenant id (from a session or API key), and tenant_self makes
// only that row visible — there is no cross-tenant listing. A missing row
// returns "", which Identity treats as "no directory entry".
func (s *Repo) TenantStatus(ctx context.Context, tenantID string) (string, error) {
	var status string
	err := s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		err := q.QueryRow(ctx, `SELECT status FROM tenants WHERE id=$1`, tenantID).Scan(&status)
		if pgadapter.IsNoRows(err) {
			return nil
		}
		return err
	})
	if err != nil {
		return "", err
	}
	return status, nil
}

func (s *Repo) Find(ctx context.Context, id string) (*tenant.Loaded, error) {
	var out *tenant.Loaded
	err := s.db.WithPlatform(ctx, func(ctx context.Context, q pgadapter.Querier) error {
		loaded, err := scanTenant(q.QueryRow(ctx, `SELECT id, slug, name, status, isolation, region, COALESCE(home_cell,''), COALESCE(key_ref,''), version
			FROM tenants WHERE id=$1`, id))
		if err != nil {
			if pgadapter.IsNoRows(err) {
				return nil
			}
			return err
		}
		out = loaded
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		return nil, tenant.ErrNotFound
	}
	return out, nil
}

func (s *Repo) List(ctx context.Context, limit int) ([]tenant.Loaded, error) {
	var out []tenant.Loaded
	err := s.db.WithPlatform(ctx, func(ctx context.Context, q pgadapter.Querier) error {
		rows, err := q.Query(ctx, `SELECT id, slug, name, status, isolation, region, COALESCE(home_cell,''), COALESCE(key_ref,''), version
			FROM tenants ORDER BY created_at DESC LIMIT $1`, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			loaded, err := scanTenant(rows)
			if err != nil {
				return err
			}
			out = append(out, *loaded)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// SlugExists checks uniqueness across all tenants. It is a control-plane read
// and uses the same platform transaction.
func (s *Repo) SlugExists(ctx context.Context, slug string) (bool, error) {
	var exists bool
	err := s.db.WithPlatform(ctx, func(ctx context.Context, q pgadapter.Querier) error {
		return q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM tenants WHERE lower(slug)=lower($1))`, slug).Scan(&exists)
	})
	return exists, err
}

// PublicFind resolves a tenant by id or slug for the public careers surface.
// It runs in a transaction that sets only app.public_tenant_slug; migration
// 0024's tenant_public_careers policy exposes the matching row and nothing
// else. The platform read policy is not used, so a public request cannot list
// tenants. Suspended/closed tenants are returned so the caller can refuse them
// without revealing the reason.
func (s *Repo) PublicFind(ctx context.Context, slugOrID string) (*tenant.Loaded, error) {
	var out *tenant.Loaded
	err := s.db.WithTx(ctx, func(ctx context.Context, q pgadapter.Querier, _ pgx.Tx) error {
		if _, err := q.Exec(ctx, "SELECT set_config('app.public_tenant_slug', $1, true)", slugOrID); err != nil {
			return err
		}
		loaded, err := scanTenant(q.QueryRow(ctx, `SELECT id, slug, name, status, isolation, region, COALESCE(home_cell,''), COALESCE(key_ref,''), version
			FROM tenants WHERE id=$1 OR lower(slug)=lower($1) LIMIT 1`, slugOrID))
		if err != nil {
			if pgadapter.IsNoRows(err) {
				return nil
			}
			return err
		}
		out = loaded
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		return nil, tenant.ErrNotFound
	}
	return out, nil
}

func scanTenant(row interface{ Scan(dest ...any) error }) (*tenant.Loaded, error) {
	var id, slug, name, status, isolation, region, homeCell, keyRef string
	var version int
	if err := row.Scan(&id, &slug, &name, &status, &isolation, &region, &homeCell, &keyRef, &version); err != nil {
		return nil, err
	}
	t := tenant.Rehydrate(id, slug, name, tenant.Status(status), tenant.IsolationTier(isolation), region, homeCell, keyRef)
	return &tenant.Loaded{Tenant: t, Version: version}, nil
}

func nullString(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return &s
}

var _ = tenantapp.ErrNotFound
