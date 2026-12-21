package domain

import "context"

// Repository stores tenant-private hiring memory. Every method takes the tenant
// id and must report another tenant's entry as not found; PostgreSQL enforces
// this with RLS plus the repository predicate.
type Repository interface {
	Save(ctx context.Context, tenantID string, m *Memory) error
	FindByID(ctx context.Context, tenantID, id string) (*Memory, error)
	// List returns every entry of the tenant (including inactive ones), newest
	// first, bounded by limit.
	List(ctx context.Context, tenantID string, limit int) ([]*Memory, error)
	// ListActive returns the active entries the AI prompt may use, oldest first
	// (stable context ordering), bounded by limit.
	ListActive(ctx context.Context, tenantID string, limit int) ([]*Memory, error)
}
