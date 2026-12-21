package tenant

import (
	"context"
	"errors"
)

// ErrVersionConflict is returned when a concurrent update changed the tenant
// between read and write. The domain Tenant has no version field in v1, so the
// PostgreSQL repository enforces compare-on-update in SQL and reports this
// sentinel; callers map it to 409.
var ErrVersionConflict = errors.New("tenant: version conflict")

// Loaded is the adapter's read model: the aggregate plus the persistence
// version. Control-plane repositories return Loaded so the service can pass the
// expected version back on save without leaking storage concerns into Tenant.
type Loaded struct {
	Tenant  *Tenant
	Version int
}

// Repository is the tenant persistence port.
type Repository interface {
	// Save inserts a new tenant (loaded.Version == 0) or updates an existing
	// one with compare-and-set on loaded.Version.
	Save(ctx context.Context, loaded Loaded) error
	Find(ctx context.Context, id string) (*Loaded, error)
	List(ctx context.Context, limit int) ([]Loaded, error)
	SlugExists(ctx context.Context, slug string) (bool, error)
	// PublicFind resolves a tenant for the public careers surface by id or
	// slug. It is not a control-plane read: PostgreSQL restricts it with the
	// narrow tenant_public_careers SELECT policy keyed by
	// app.public_tenant_slug, so only the requested tenant row is visible.
	// Suspended/closed tenants are still returned here so the caller can
	// refuse them without revealing why.
	PublicFind(ctx context.Context, slugOrID string) (*Loaded, error)
}
