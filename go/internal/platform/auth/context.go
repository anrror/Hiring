// Package auth defines the authenticated principal handed to application
// services. Transport layers (HTTP/gRPC) verify credentials and populate it;
// application code never trusts user/tenant values taken from request bodies.
package auth

import (
	"context"
	"errors"
	"strings"

	"github.com/anrror/Hiring/go/internal/platform/tenant"
)

// Role is a tenant-scoped role. Platform roles are separate and not tenant
// members; they cannot read candidate content by default.
type Role string

const (
	RoleAdmin       Role = "admin"
	RoleRecruiter   Role = "recruiter"
	RoleInterviewer Role = "interviewer"
	RoleObserver    Role = "observer"
	RoleAuditor     Role = "auditor"
)

type Principal struct {
	UserID     string
	TenantID   tenant.ID
	Membership string
	Role       Role
	// PlatformAdmin principals are not tenant members and cannot read candidate
	// content through tenant use cases.
	PlatformAdmin bool
	// Candidate marks a synthetic principal representing a public applicant.
	// It has no tenant membership; auth.Guard rejects it, and it exists only to
	// attribute public-application audit events to the candidate.
	Candidate bool
	// Machine is true for API-key principals. Their authority is the explicit
	// scope list, not a human role; transports must enforce scopes.
	Machine bool
	// Scopes are used by machine credentials (API keys). Empty for users.
	Scopes []string
}

var ErrMissing = errors.New("auth: missing principal")

type key struct{}

// With inserts p into ctx.
func With(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, key{}, p)
}

// From returns the authenticated principal. A server-side error, not a 403,
// signals that authentication plumbing is broken.
func From(ctx context.Context) (Principal, error) {
	p, ok := ctx.Value(key{}).(Principal)
	if !ok || p.UserID == "" {
		return Principal{}, ErrMissing
	}
	return p, nil
}

// RequireTenantCrossCheck fails when the principal's tenant does not match the
// explicitly supplied business tenant (defence against confused-deputy bugs).
func (p Principal) RequireTenantCrossCheck(t tenant.ID) error {
	if p.TenantID == "" || t == "" || p.TenantID != t {
		return errors.New("auth: principal does not belong to requested tenant")
	}
	return nil
}

// Canonical API-key scopes. A machine key may only use the operations listed
// for its scopes; the transport enforces them (fail closed for unmapped routes).
// Admin-only approvals are intentionally not grantable to machine keys.
var machineScopes = []string{
	"jobs:read", "jobs:write",
	"interviews:read", "interviews:write",
	"applications:write", "evaluations:read", "evaluations:write",
	"offers:write", "agent:read", "agent:write",
}

// IsKnownScope reports whether s is a grantable API-key scope.
func IsKnownScope(s string) bool {
	for _, known := range machineScopes {
		if s == known {
			return true
		}
	}
	return false
}

// MachineScopes returns a copy of the grantable scope catalog.
func MachineScopes() []string { return append([]string(nil), machineScopes...) }

// HasScope reports whether p carries scope. Machine principals always have an
// explicit (possibly empty) scope set.
func (p Principal) HasScope(scope string) bool {
	for _, s := range p.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

// AuditActor returns the audit actor type and id that should be attributed for
// an action performed by this principal. Machine keys record as "api_key" (not
// as the human recruiter role), so the audit chain distinguishes automation
// from human decisions.
func (p Principal) AuditActor() (actorType, actorID string) {
	if p.Machine {
		// UserID is "apikey:" + key id for machine principals. The audit actor
		// id is the key id itself (Membership carries it as well).
		id := p.Membership
		if id == "" {
			id = strings.TrimPrefix(p.UserID, "apikey:")
		}
		return "api_key", id
	}
	if p.PlatformAdmin {
		return "user", p.UserID
	}
	if p.Candidate {
		return "candidate", p.UserID
	}
	return "user", p.UserID
}

// EventMetadata returns the envelope metadata that attributes an event to the
// acting principal. Application services attach it when publishing so the audit
// consumer can record the real actor after the async hop.
func EventMetadata(ctx context.Context) map[string]string {
	p, err := From(ctx)
	if err != nil {
		return nil
	}
	actorType, actorID := p.AuditActor()
	return map[string]string{
		"actor_type": actorType,
		"actor_id":   actorID,
	}
}
