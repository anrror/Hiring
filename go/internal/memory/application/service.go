// Package application holds Hiring Memory use cases: tenant-private, human
// curated hiring knowledge. Reads are admin/recruiter/auditor; writes are
// admin/recruiter; memory is context for AI runs, never a hiring decision.
package application

import (
	"context"
	"errors"
	"strings"
	"time"

	domain "github.com/anrror/Hiring/go/internal/memory/domain"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/events"
)

// MemoryView is the API representation of a memory entry.
type MemoryView struct {
	ID         string    `json:"id"`
	Kind       string    `json:"kind"`
	Title      string    `json:"title"`
	Content    string    `json:"content"`
	SourceType string    `json:"source_type,omitempty"`
	SourceID   string    `json:"source_id,omitempty"`
	Active     bool      `json:"active"`
	CreatedBy  string    `json:"created_by,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// CreateRequest is the application-level payload for a new memory entry.
type CreateRequest struct {
	Kind    string
	Title   string
	Content string
}

// UpdateRequest edits a memory entry. Nil fields are left unchanged, so an
// entry can be deactivated without resending its text.
type UpdateRequest struct {
	Title   *string
	Content *string
	Active  *bool
}

// Service implements the Hiring Memory use cases.
type Service struct {
	repo  domain.Repository
	bus   events.Bus
	clock clock.Clock
}

func NewService(repo domain.Repository, clk clock.Clock) *Service {
	if clk == nil {
		clk = clock.System{}
	}
	return &Service{repo: repo, clock: clk}
}

// WithEventBus enables publication of memory domain events into the outbox and
// from there into the tenant audit chain.
func (s *Service) WithEventBus(b events.Bus) *Service {
	s.bus = b
	return s
}

func toView(m *domain.Memory) MemoryView {
	return MemoryView{ID: m.ID(), Kind: string(m.Kind()), Title: m.Title(), Content: m.Content(),
		SourceType: m.SourceType(), SourceID: m.SourceID(), Active: m.Active(), CreatedBy: m.CreatedBy(),
		CreatedAt: m.CreatedAt(), UpdatedAt: m.UpdatedAt()}
}

func (s *Service) publish(ctx context.Context, tenantID string, m *domain.Memory) error {
	if s.bus == nil {
		return nil
	}
	for _, ev := range m.Events() {
		meta := auth.EventMetadata(ctx)
		env := events.Envelope{TenantID: tenantID, Name: ev.Name, OccurredAt: ev.OccurredAt, Payload: ev.Payload, Metadata: meta}
		if err := s.bus.Publish(ctx, env); err != nil {
			return apperr.Internal(err)
		}
	}
	m.ClearEvents()
	return nil
}

func mapDomainErr(err error) error {
	var ae *apperr.Error
	if errors.As(err, &ae) {
		return ae
	}
	switch {
	case errors.Is(err, domain.ErrInvalidInput):
		return apperr.Invalid(err.Error())
	case errors.Is(err, domain.ErrNotFound):
		return apperr.NotFound("hiring memory entry not found")
	case errors.Is(err, domain.ErrVersionConflict):
		return apperr.Conflict("hiring memory entry was modified concurrently")
	}
	return apperr.Internal(err)
}

// List returns the tenant's memory entries (including inactive), newest first.
// Admins, recruiters and auditors may read; interviewers, observers and machine
// credentials may not.
func (s *Service) List(ctx context.Context, limit int) ([]MemoryView, error) {
	p, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter, auth.RoleAuditor)
	if err != nil {
		return nil, err
	}
	if p.Machine {
		return nil, apperr.Forbidden("api keys cannot read hiring memory")
	}
	if limit <= 0 || limit > 200 {
		limit = 200
	}
	rows, err := s.repo.List(ctx, string(tid), limit)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	out := make([]MemoryView, 0, len(rows))
	for _, m := range rows {
		out = append(out, toView(m))
	}
	return out, nil
}

// MemoryContext is one active entry passed to another context (the Agent prompt
// context adapter). It carries the fields the prompt may use.
type MemoryContext struct {
	Kind    string
	Title   string
	Content string
}

// ListActiveForTenant is the internal, non-user-facing read used by the
// composition root when another context (Agent) needs the tenant's active
// memory. It is explicitly tenant-scoped by the caller, which already verified
// the authenticated tenant; it never lists another tenant's entries because the
// repository is tenant-partitioned. Retired entries are excluded.
func (s *Service) ListActiveForTenant(ctx context.Context, tenantID string, limit int) ([]MemoryContext, error) {
	if strings.TrimSpace(tenantID) == "" {
		return nil, apperr.Invalid("tenant id is required")
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := s.repo.ListActive(ctx, tenantID, limit)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	out := make([]MemoryContext, 0, len(rows))
	for _, m := range rows {
		out = append(out, MemoryContext{Kind: string(m.Kind()), Title: m.Title(), Content: m.Content()})
	}
	return out, nil
}

// Get returns one memory entry of the caller's tenant.
func (s *Service) Get(ctx context.Context, id string) (*MemoryView, error) {
	p, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter, auth.RoleAuditor)
	if err != nil {
		return nil, err
	}
	if p.Machine {
		return nil, apperr.Forbidden("api keys cannot read hiring memory")
	}
	m, err := s.repo.FindByID(ctx, string(tid), id)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	v := toView(m)
	return &v, nil
}

// Create adds a human-curated memory entry (admin/recruiter). The kind must be
// one of the known kinds; an unknown kind is a validation error rather than a
// silent coercion to "note".
func (s *Service) Create(ctx context.Context, req CreateRequest) (*MemoryView, error) {
	p, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	m, err := domain.NewMemory(string(tid), domain.Kind(strings.TrimSpace(req.Kind)), req.Title, req.Content, p.UserID, s.clock.Now())
	if err != nil {
		return nil, mapDomainErr(err)
	}
	if err := s.repo.Save(ctx, string(tid), m); err != nil {
		return nil, mapDomainErr(err)
	}
	if err := s.publish(ctx, string(tid), m); err != nil {
		return nil, err
	}
	v := toView(m)
	return &v, nil
}

// Update edits or (de)activates a memory entry (admin/recruiter). Changing the
// text and deactivating are both allowed; every real change emits one event.
func (s *Service) Update(ctx context.Context, id string, req UpdateRequest) (*MemoryView, error) {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	m, err := s.repo.FindByID(ctx, string(tid), id)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	if err := m.Update(req.Title, req.Content, req.Active, s.clock.Now()); err != nil {
		return nil, mapDomainErr(err)
	}
	if err := s.repo.Save(ctx, string(tid), m); err != nil {
		return nil, mapDomainErr(err)
	}
	if err := s.publish(ctx, string(tid), m); err != nil {
		return nil, err
	}
	v := toView(m)
	return &v, nil
}
