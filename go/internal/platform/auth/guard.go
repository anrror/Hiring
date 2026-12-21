package auth

import (
	"context"

	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
)

// Guard extracts the principal and tenant from ctx, verifies the principal
// belongs to that tenant, and optionally requires one of roles. Missing
// authentication context is an internal plumbing failure: fail closed.
func Guard(ctx context.Context, roles ...Role) (Principal, tenant.ID, error) {
	p, err := From(ctx)
	if err != nil {
		return Principal{}, "", apperr.Unauthenticated("authentication required")
	}
	tid, err := tenant.From(ctx)
	if err != nil {
		return Principal{}, "", apperr.Internal(tenant.ErrMissing)
	}
	if err := p.RequireTenantCrossCheck(tid); err != nil {
		return Principal{}, "", apperr.Forbidden("principal does not belong to requested tenant")
	}
	// Platform administrators are not tenant members and must never exercise
	// tenant-scoped candidate/interview use cases.
	if p.PlatformAdmin {
		return Principal{}, "", apperr.Forbidden("platform administrators cannot use tenant use cases")
	}
	if p.Candidate {
		return Principal{}, "", apperr.Forbidden("candidates cannot use tenant use cases")
	}
	if len(roles) > 0 && !p.HasRole(roles...) {
		return Principal{}, "", apperr.Forbidden("role not permitted")
	}
	return p, tid, nil
}

// PlatformGuard requires a platform administrator. Platform administrators are
// not tenant members and have no tenant context.
func PlatformGuard(ctx context.Context) (Principal, error) {
	p, err := From(ctx)
	if err != nil {
		return Principal{}, apperr.Unauthenticated("authentication required")
	}
	if !p.PlatformAdmin {
		return Principal{}, apperr.Forbidden("platform administrator required")
	}
	return p, nil
}

// HasRole reports whether p holds any of roles.
func (p Principal) HasRole(roles ...Role) bool {
	for _, r := range roles {
		if p.Role == r {
			return true
		}
	}
	return false
}

// IsAdmin reports whether the principal is a tenant administrator.
func (p Principal) IsAdmin() bool { return p.Role == RoleAdmin }

// CanManageHiring reports whether the principal can perform recruiting writes.
func (p Principal) CanManageHiring() bool { return p.Role == RoleAdmin || p.Role == RoleRecruiter }
