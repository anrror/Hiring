// Package application holds tenant control-plane use cases. These operations
// are platform-admin only (auth.PlatformGuard): creating a tenant, listing
// tenants, changing a tenant's lifecycle and assigning its cell. Tenant-facing
// use cases never call this package.
package application

import (
	"context"
	"errors"
	"strings"

	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/idgen"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
)

// Auditor records control-plane actions into the tenant's audit chain. The
// adapter resolves the acting platform admin from the request context, so the
// use case does not need to know the audit context's field layout.
type Auditor interface {
	RecordTenantEvent(ctx context.Context, tenantID, action, entityID string, metadata map[string]any) error
}

// Service implements tenant lifecycle use cases.
type Service struct {
	repo    tenant.Repository
	clock   clock.Clock
	auditor Auditor
}

func NewService(repo tenant.Repository, clk clock.Clock) *Service {
	if clk == nil {
		clk = clock.System{}
	}
	return &Service{repo: repo, clock: clk}
}

// WithAuditor enables audit recording for control-plane tenant mutations.
func (s *Service) WithAuditor(a Auditor) *Service {
	s.auditor = a
	return s
}

func (s *Service) audit(ctx context.Context, tenantID, action, entityID string, metadata map[string]any) {
	if s.auditor == nil {
		return
	}
	// A failed audit write must not hide the successful control-plane change;
	// the caller sees the new state and the event is surfaced in logs through
	// the adapter. (A stricter build would make the write transactional.)
	_ = s.auditor.RecordTenantEvent(ctx, tenantID, action, entityID, metadata)
}

type CreateRequest struct {
	Slug      string
	Name      string
	Region    string
	Isolation string
	Cell      string
}

type View struct {
	ID        string `json:"id"`
	Slug      string `json:"slug"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	Isolation string `json:"isolation"`
	Region    string `json:"region"`
	HomeCell  string `json:"home_cell,omitempty"`
	KeyRef    string `json:"key_ref,omitempty"`
}

// Create registers a new tenant. Tenant IDs are generated server-side; there is
// no way for a caller to choose an existing id. New tenants start active;
// lifecycle transitions happen through independent use cases.
func (s *Service) Create(ctx context.Context, req CreateRequest) (*View, error) {
	if _, err := auth.PlatformGuard(ctx); err != nil {
		return nil, err
	}
	slug := strings.ToLower(strings.TrimSpace(req.Slug))
	if slug != "" {
		if exists, err := s.repo.SlugExists(ctx, slug); err != nil {
			return nil, apperr.Internal(err)
		} else if exists {
			return nil, apperr.Conflict("tenant slug already exists")
		}
	}
	isolation := tenant.IsolationTier(strings.TrimSpace(req.Isolation))
	if isolation == "" {
		isolation = tenant.TierPooled
	}
	t, err := tenant.NewTenant(idgen.New("tnt"), slug, req.Name, req.Region, isolation, s.clock.Now().UTC().Format("2006-01-02T15:04:05Z"))
	if err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	if req.Cell != "" {
		if err := t.AssignCell(req.Cell); err != nil {
			return nil, apperr.Invalid(err.Error())
		}
	}
	if err := s.repo.Save(ctx, tenant.Loaded{Tenant: t, Version: 0}); err != nil {
		if errors.Is(err, tenant.ErrSlugExists) {
			return nil, apperr.Conflict("tenant slug already exists")
		}
		return nil, apperr.Internal(err)
	}
	s.audit(ctx, t.ID(), "platform.tenant_created", t.ID(), map[string]any{
		"slug": t.Slug(), "isolation": string(t.Isolation()), "region": t.Region(),
	})
	return toView(t), nil
}

// List returns tenants for the control plane, newest first (bounded limit).
func (s *Service) List(ctx context.Context, limit int) ([]View, error) {
	if _, err := auth.PlatformGuard(ctx); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.repo.List(ctx, limit)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	out := make([]View, 0, len(rows))
	for _, row := range rows {
		out = append(out, *toView(row.Tenant))
	}
	return out, nil
}

// Get returns one tenant by id.
func (s *Service) Get(ctx context.Context, id string) (*View, error) {
	if _, err := auth.PlatformGuard(ctx); err != nil {
		return nil, err
	}
	loaded, err := s.repo.Find(ctx, id)
	if err != nil {
		return nil, mapErr(err)
	}
	return toView(loaded.Tenant), nil
}

// Suspend blocks tenant API access without deleting data.
func (s *Service) Suspend(ctx context.Context, id string) (*View, error) {
	return s.transition(ctx, id, "platform.tenant_suspended", func(t *tenant.Tenant) error { return t.Suspend() })
}

// Reactivate returns a suspended tenant to service.
func (s *Service) Reactivate(ctx context.Context, id string) (*View, error) {
	return s.transition(ctx, id, "platform.tenant_reactivated", func(t *tenant.Tenant) error { return t.Reactivate() })
}

// Close permanently closes a tenant. Data deletion is a separate workflow.
func (s *Service) Close(ctx context.Context, id string) (*View, error) {
	return s.transition(ctx, id, "platform.tenant_closed", func(t *tenant.Tenant) error { return t.Close() })
}

// AssignCell places a tenant on a cell.
func (s *Service) AssignCell(ctx context.Context, id, cell string) (*View, error) {
	return s.transition(ctx, id, "platform.tenant_cell_assigned", func(t *tenant.Tenant) error { return t.AssignCell(cell) })
}

func (s *Service) transition(ctx context.Context, id, action string, fn func(*tenant.Tenant) error) (*View, error) {
	if _, err := auth.PlatformGuard(ctx); err != nil {
		return nil, err
	}
	loaded, err := s.repo.Find(ctx, id)
	if err != nil {
		return nil, mapErr(err)
	}
	if err := fn(loaded.Tenant); err != nil {
		if errors.Is(err, tenant.ErrInvalidTransition) {
			return nil, apperr.Conflict("tenant status transition not allowed")
		}
		return nil, apperr.Invalid(err.Error())
	}
	if err := s.repo.Save(ctx, *loaded); err != nil {
		if errors.Is(err, tenant.ErrVersionConflict) {
			return nil, apperr.Conflict("tenant modified concurrently")
		}
		return nil, apperr.Internal(err)
	}
	meta := map[string]any{"status": string(loaded.Tenant.Status())}
	if action == "platform.tenant_cell_assigned" {
		meta["cell"] = loaded.Tenant.HomeCell()
	}
	s.audit(ctx, id, action, loaded.Tenant.ID(), meta)
	return toView(loaded.Tenant), nil
}

func toView(t *tenant.Tenant) *View {
	return &View{ID: t.ID(), Slug: t.Slug(), Name: t.Name(), Status: string(t.Status()),
		Isolation: string(t.Isolation()), Region: t.Region(), HomeCell: t.HomeCell(), KeyRef: t.KeyRef()}
}

func mapErr(err error) error {
	if errors.Is(err, tenant.ErrNotFound) {
		return apperr.NotFound("tenant not found")
	}
	return apperr.Internal(err)
}

// ErrNotFound is a convenience alias used by adapters; the canonical sentinel
// lives in the tenant package.
var ErrNotFound = tenant.ErrNotFound
