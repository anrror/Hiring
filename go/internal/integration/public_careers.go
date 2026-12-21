package integration

import (
	"context"
	"errors"

	"github.com/anrror/Hiring/go/internal/platform/tenant"
	recruitingapp "github.com/anrror/Hiring/go/internal/recruiting/application"
)

// publicTenantResolver adapts the tenant repository's narrow PublicFind read to
// the Recruiting context's public-careers port. It is the only place that knows
// both contexts. The PostgreSQL implementation runs under the tenant_public_careers
// policy (migration 0024), so only the requested tenant row is visible.
type publicTenantResolver struct {
	repo tenant.Repository
}

func newPublicTenantResolver(repo tenant.Repository) recruitingapp.PublicCareersTenantResolver {
	return &publicTenantResolver{repo: repo}
}

func (r *publicTenantResolver) ResolvePublicTenant(ctx context.Context, slugOrID string) (*recruitingapp.PublicCareersTenant, string, error) {
	loaded, err := r.repo.PublicFind(ctx, slugOrID)
	if err != nil {
		if errors.Is(err, tenant.ErrNotFound) {
			return nil, "", tenant.ErrNotFound
		}
		return nil, "", err
	}
	t := loaded.Tenant
	return &recruitingapp.PublicCareersTenant{ID: t.ID(), Slug: t.Slug(), Name: t.Name()}, string(t.Status()), nil
}
