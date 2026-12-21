// Package memory is an in-memory tenant repository for tests and local runs.
package memory

import (
	"context"
	"strings"
	"sync"

	"github.com/anrror/Hiring/go/internal/platform/tenant"
)

type Repo struct {
	mu      sync.RWMutex
	tenants map[string]*tenant.Tenant
}

func NewRepo() *Repo { return &Repo{tenants: map[string]*tenant.Tenant{}} }

func (r *Repo) Save(_ context.Context, loaded tenant.Loaded) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.tenants[loaded.Tenant.ID()] == nil {
		r.tenants[loaded.Tenant.ID()] = loaded.Tenant
		return nil
	}
	r.tenants[loaded.Tenant.ID()] = loaded.Tenant
	return nil
}

// TenantStatus reports a tenant's lifecycle status for the Identity service.
func (r *Repo) TenantStatus(_ context.Context, tenantID string) (string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t := r.tenants[tenantID]
	if t == nil {
		return "", nil
	}
	return string(t.Status()), nil
}

func (r *Repo) Find(_ context.Context, id string) (*tenant.Loaded, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t := r.tenants[id]
	if t == nil {
		return nil, tenant.ErrNotFound
	}
	return &tenant.Loaded{Tenant: t, Version: 1}, nil
}

func (r *Repo) List(_ context.Context, limit int) ([]tenant.Loaded, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]tenant.Loaded, 0, len(r.tenants))
	for _, t := range r.tenants {
		out = append(out, tenant.Loaded{Tenant: t, Version: 1})
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (r *Repo) SlugExists(_ context.Context, slug string) (bool, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, t := range r.tenants {
		if strings.EqualFold(t.Slug(), slug) {
			return true, nil
		}
	}
	return false, nil
}

// PublicFind resolves a tenant by id or slug for the public careers surface.
// It mirrors the PostgreSQL narrow public policy: only the requested tenant is
// returned, and it never lists other tenants.
func (r *Repo) PublicFind(_ context.Context, slugOrID string) (*tenant.Loaded, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, t := range r.tenants {
		if t.ID() == slugOrID || strings.EqualFold(t.Slug(), slugOrID) {
			return &tenant.Loaded{Tenant: t, Version: 1}, nil
		}
	}
	return nil, tenant.ErrNotFound
}

var _ tenant.Repository = (*Repo)(nil)
