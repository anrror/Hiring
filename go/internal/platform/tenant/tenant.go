// Package tenant models the Tenant bounded context and its read-only view for
// the rest of the system. Tenant metadata is control-plane data: it never
// contains candidate content.
package tenant

import (
	"errors"
	"strings"
)

// IsolationTier controls where a tenant's data lives and who can share a Cell.
type IsolationTier string

const (
	TierPooled IsolationTier = "pooled"
	TierBridge IsolationTier = "bridge"
	TierSilo   IsolationTier = "silo"
)

// Status is the tenant lifecycle. Suspended tenants are denied access but their
// data is retained for recovery/audit.
type Status string

const (
	StatusActive    Status = "active"
	StatusSuspended Status = "suspended"
	StatusClosed    Status = "closed"
)

// Tenant is the aggregate root of the tenant context.
type Tenant struct {
	id        string
	slug      string
	name      string
	status    Status
	isolation IsolationTier
	region    string
	homeCell  string
	keyRef    string
	createdAt string
	updatedAt string
}

// Domain errors.
var (
	ErrInvalidTransition = errors.New("tenant: invalid status transition")
	ErrSlugInvalid       = errors.New("tenant: invalid slug")
	ErrNotFound          = errors.New("tenant: not found")
	ErrSlugExists        = errors.New("tenant: slug already exists")
)

// NewTenant validates creation invariants.
func NewTenant(id, slug, name, region string, isolation IsolationTier, now string) (*Tenant, error) {
	if strings.TrimSpace(id) == "" {
		return nil, errors.New("tenant: id is required")
	}
	slug = strings.ToLower(strings.TrimSpace(slug))
	if !validSlug(slug) {
		return nil, ErrSlugInvalid
	}
	if strings.TrimSpace(name) == "" {
		return nil, errors.New("tenant: name is required")
	}
	switch isolation {
	case TierPooled, TierBridge, TierSilo:
	default:
		return nil, errors.New("tenant: invalid isolation tier")
	}
	if strings.TrimSpace(region) == "" {
		return nil, errors.New("tenant: region is required")
	}
	return &Tenant{
		id: id, slug: slug, name: name, status: StatusActive,
		isolation: isolation, region: region, createdAt: now, updatedAt: now,
	}, nil
}

func validSlug(s string) bool {
	if len(s) < 2 || len(s) > 63 {
		return false
	}
	for i, r := range s {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			continue
		}
		if r == '-' && i > 0 && i < len(s)-1 {
			continue
		}
		return false
	}
	return true
}

func (t *Tenant) ID() string               { return t.id }
func (t *Tenant) Slug() string             { return t.slug }
func (t *Tenant) Name() string             { return t.name }
func (t *Tenant) Status() Status           { return t.status }
func (t *Tenant) Isolation() IsolationTier { return t.isolation }
func (t *Tenant) Region() string           { return t.region }
func (t *Tenant) HomeCell() string         { return t.homeCell }
func (t *Tenant) KeyRef() string           { return t.keyRef }

// AssignCell places the tenant in a cell. This is control-plane state; the
// edge router caches it. Only pooled/bridge tenants may share; silo tenants need
// their own cell.
func (t *Tenant) AssignCell(cell string) error {
	if strings.TrimSpace(cell) == "" {
		return errors.New("tenant: cell is required")
	}
	t.homeCell = cell
	return nil
}

// Suspend blocks tenant access without deleting data.
func (t *Tenant) Suspend() error {
	if t.status != StatusActive {
		return ErrInvalidTransition
	}
	t.status = StatusSuspended
	return nil
}

// Reactivate returns a suspended tenant to service. Closed tenants cannot be
// reopened without a data restoration process.
func (t *Tenant) Reactivate() error {
	if t.status != StatusSuspended {
		return ErrInvalidTransition
	}
	t.status = StatusActive
	return nil
}

// Close is terminal; data deletion is a separate workflow.
func (t *Tenant) Close() error {
	if t.status == StatusClosed {
		return ErrInvalidTransition
	}
	t.status = StatusClosed
	return nil
}

// CanServe requests: only active tenants may use tenant APIs.
func (t *Tenant) CanServe() bool { return t.status == StatusActive }

// Rehydrate restores a tenant from storage.
func Rehydrate(id, slug, name string, status Status, isolation IsolationTier, region, cell, keyRef string) *Tenant {
	return &Tenant{id: id, slug: slug, name: name, status: status, isolation: isolation, region: region, homeCell: cell, keyRef: keyRef}
}
