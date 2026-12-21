package domain

import "context"

// Repository stores tenant-scoped notifications. Every method takes tenantID
// first; PostgreSQL enforces this with RLS plus the repository predicate.
type Repository interface {
	// Save inserts or updates with optimistic locking: a stale BaseVersion
	// returns ErrVersionConflict (the same contract as the other contexts).
	Save(ctx context.Context, tenantID string, n *Notification) error
	FindByID(ctx context.Context, tenantID, id string) (*Notification, error)
	// List returns the tenant's notifications, newest first, bounded by limit.
	List(ctx context.Context, tenantID string, limit int) ([]*Notification, error)
}
