// Package domain is the Identity bounded context: users, tenant memberships,
// API keys and authentication session records. It deliberately has no HTTP or
// database imports.
package domain

import (
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anrror/Hiring/go/internal/platform/ddd"
	"github.com/anrror/Hiring/go/internal/platform/idgen"
)

// Role is a tenant-scoped role. It mirrors the platform principal role values.
type Role string

const (
	RoleAdmin       Role = "admin"
	RoleRecruiter   Role = "recruiter"
	RoleInterviewer Role = "interviewer"
	RoleObserver    Role = "observer"
	RoleAuditor     Role = "auditor"
)

func (r Role) Valid() bool {
	switch r {
	case RoleAdmin, RoleRecruiter, RoleInterviewer, RoleObserver, RoleAuditor:
		return true
	}
	return false
}

var (
	ErrInvalidEmail      = errors.New("identity: invalid email")
	ErrWeakPassword      = errors.New("identity: password too short")
	ErrInvalidRole       = errors.New("identity: invalid role")
	ErrUserInactive      = errors.New("identity: user inactive")
	ErrMembershipExists  = errors.New("identity: membership already exists")
	ErrInvalidTransition = errors.New("identity: invalid transition")
	ErrKeyExpired        = errors.New("identity: api key expired or revoked")
	ErrMFARequired       = errors.New("identity: mfa required")
)

// User is the global identity of a person. Tenant access lives in Membership.
type User struct {
	ddd.Aggregate
	id            string
	email         string
	name          string
	passwordHash  string
	active        bool
	mfaEnabled    bool
	mfaSecret     string
	platformAdmin bool
	createdAt     time.Time
}

// NewUser validates identity invariants and creates an active user.
func NewUser(email, name, passwordHash string, now time.Time) (*User, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if _, err := mail.ParseAddress(email); err != nil || !strings.Contains(email, "@") {
		return nil, ErrInvalidEmail
	}
	if utf8.RuneCountInString(strings.TrimSpace(name)) == 0 || utf8.RuneCountInString(name) > 120 {
		return nil, errors.New("identity: name is required (max 120 chars)")
	}
	if strings.TrimSpace(passwordHash) == "" {
		return nil, errors.New("identity: password hash is required")
	}
	u := &User{
		Aggregate: ddd.NewAggregate(), id: idgen.New("usr"), email: email,
		name: strings.TrimSpace(name), passwordHash: passwordHash, active: true, createdAt: now,
	}
	u.Raise("identity.user_created", now, map[string]any{"user_id": u.id})
	return u, nil
}

// RehydrateUser restores a user from storage.
func RehydrateUser(id, email, name, passwordHash string, active, mfaEnabled bool, mfaSecret string, platformAdmin bool, version int, createdAt time.Time) *User {
	u := &User{Aggregate: ddd.NewAggregate(), id: id, email: email, name: name, passwordHash: passwordHash, active: active,
		mfaEnabled: mfaEnabled, mfaSecret: mfaSecret, platformAdmin: platformAdmin, createdAt: createdAt}
	u.Restore(version)
	return u
}

func (u *User) ID() string            { return u.id }
func (u *User) Email() string         { return u.email }
func (u *User) Name() string          { return u.name }
func (u *User) PasswordHash() string  { return u.passwordHash }
func (u *User) Active() bool          { return u.active }
func (u *User) MFAEnabled() bool      { return u.mfaEnabled }
func (u *User) MFASecret() string     { return u.mfaSecret }
func (u *User) CreatedAt() time.Time  { return u.createdAt }
func (u *User) IsPlatformAdmin() bool { return u.platformAdmin }

// GrantPlatformAdmin marks the account as a platform operator. Platform admins
// are not tenant members and can only use the control-plane service, which is
// guarded separately by auth.PlatformGuard.
func (u *User) GrantPlatformAdmin(now time.Time) error {
	if u.platformAdmin {
		return ErrInvalidTransition
	}
	u.platformAdmin = true
	u.Raise("identity.platform_admin_granted", now, map[string]any{"user_id": u.id})
	return nil
}

// Deactivate blocks login while preserving audit references.
func (u *User) Deactivate(now time.Time) error {
	if !u.active {
		return ErrInvalidTransition
	}
	u.active = false
	u.Raise("identity.user_deactivated", now, map[string]any{"user_id": u.id})
	return nil
}

// SetPendingMFASecret stores a newly generated TOTP secret without enabling
// MFA. Enrollment completes only when the user confirms a code (EnableMFA), so
// a user cannot be locked out by a secret they did not scan. No domain event is
// raised here: the account's security state has not changed yet.
func (u *User) SetPendingMFASecret(secret string) error {
	if strings.TrimSpace(secret) == "" {
		return errors.New("identity: mfa secret required")
	}
	u.mfaSecret = secret
	return nil
}

// EnableMFA stores a TOTP secret and enables MFA. The secret must already be
// encrypted-at-rest by the adapter; the domain never logs it.
func (u *User) EnableMFA(secret string, now time.Time) error {
	if len(secret) < 16 {
		return errors.New("identity: mfa secret too short")
	}
	u.mfaSecret = secret
	u.mfaEnabled = true
	u.Raise("identity.mfa_enabled", now, map[string]any{"user_id": u.id})
	return nil
}

// DisableMFA removes MFA.
func (u *User) DisableMFA(now time.Time) error {
	if !u.mfaEnabled {
		return ErrInvalidTransition
	}
	u.mfaEnabled = false
	u.mfaSecret = ""
	u.Raise("identity.mfa_disabled", now, map[string]any{"user_id": u.id})
	return nil
}

// Membership grants a user a role in a tenant. It is the unit of tenant access;
// one user may have memberships in several tenants with different roles.
type Membership struct {
	ddd.Aggregate
	id        string
	tenantID  string
	userID    string
	role      Role
	active    bool
	invitedAt time.Time
	joinedAt  *time.Time
}

func NewMembership(tenantID, userID string, role Role, now time.Time) (*Membership, error) {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(userID) == "" {
		return nil, errors.New("identity: tenant and user are required")
	}
	if !role.Valid() {
		return nil, ErrInvalidRole
	}
	m := &Membership{Aggregate: ddd.NewAggregate(), id: idgen.New("mem"), tenantID: tenantID,
		userID: userID, role: role, active: true, invitedAt: now}
	m.Raise("identity.membership_created", now, map[string]any{"membership_id": m.id, "tenant_id": tenantID, "user_id": userID, "role": string(role)})
	return m, nil
}

func RehydrateMembership(id, tenantID, userID string, role Role, active bool, version int) *Membership {
	m := &Membership{Aggregate: ddd.NewAggregate(), id: id, tenantID: tenantID, userID: userID, role: role, active: active}
	m.Restore(version)
	return m
}

func (m *Membership) ID() string       { return m.id }
func (m *Membership) TenantID() string { return m.tenantID }
func (m *Membership) UserID() string   { return m.userID }
func (m *Membership) Role() Role       { return m.role }
func (m *Membership) Active() bool     { return m.active }

// ChangeRole updates the role. The role set is fixed; custom roles need a
// separate policy model and are out of scope.
func (m *Membership) ChangeRole(role Role, now time.Time) error {
	if !role.Valid() {
		return ErrInvalidRole
	}
	if m.role == role {
		return nil
	}
	old := m.role
	m.role = role
	m.Raise("identity.role_changed", now, map[string]any{"membership_id": m.id, "from": string(old), "to": string(role)})
	return nil
}

func (m *Membership) Deactivate(now time.Time) error {
	if !m.active {
		return ErrInvalidTransition
	}
	m.active = false
	m.Raise("identity.membership_deactivated", now, map[string]any{"membership_id": m.id})
	return nil
}

// Reactivate restores a previously deactivated membership. Deactivation keeps
// the membership row so audit references and history survive; reactivation
// re-enables tenant access without creating a second membership for the same
// user (the database has a unique (tenant_id, user_id) constraint).
func (m *Membership) Reactivate(now time.Time) error {
	if m.active {
		return ErrInvalidTransition
	}
	m.active = true
	m.Raise("identity.membership_reactivated", now, map[string]any{"membership_id": m.id})
	return nil
}

// APIKey is a machine credential scoped to one tenant. Only the hash is stored;
// the raw key is returned once at creation by the application layer.
type APIKey struct {
	ddd.Aggregate
	id         string
	tenantID   string
	name       string
	prefix     string
	hash       string
	scopes     []string
	expiresAt  *time.Time
	revokedAt  *time.Time
	lastUsedAt *time.Time
	createdBy  string
	createdAt  time.Time
}

// NewAPIKey validates and creates a key record. hash is computed by the caller;
// prefix is a short display-only fragment of the raw key.
func NewAPIKey(tenantID, name, prefix, hash, createdBy string, scopes []string, expiresAt *time.Time, now time.Time) (*APIKey, error) {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(createdBy) == "" {
		return nil, errors.New("identity: tenant and creator are required")
	}
	if strings.TrimSpace(name) == "" || len(name) > 100 {
		return nil, errors.New("identity: api key name is required (max 100 chars)")
	}
	if strings.TrimSpace(hash) == "" {
		return nil, errors.New("identity: key hash is required")
	}
	if expiresAt != nil && !expiresAt.After(now) {
		return nil, errors.New("identity: expiry must be in the future")
	}
	cleaned := make([]string, 0, len(scopes))
	seen := map[string]bool{}
	for _, s := range scopes {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		cleaned = append(cleaned, s)
	}
	if len(cleaned) == 0 {
		return nil, errors.New("identity: at least one scope is required")
	}
	k := &APIKey{Aggregate: ddd.NewAggregate(), id: idgen.New("key"), tenantID: tenantID, name: name,
		prefix: prefix, hash: hash, scopes: cleaned, expiresAt: expiresAt, createdBy: createdBy, createdAt: now}
	k.Raise("identity.api_key_created", now, map[string]any{"api_key_id": k.id, "tenant_id": tenantID})
	return k, nil
}

func RehydrateAPIKey(id, tenantID, name, prefix, hash string, scopes []string, expiresAt, revokedAt, lastUsedAt *time.Time, createdBy string, version int, createdAt time.Time) *APIKey {
	k := &APIKey{Aggregate: ddd.NewAggregate(), id: id, tenantID: tenantID, name: name, prefix: prefix, hash: hash, scopes: scopes,
		expiresAt: expiresAt, revokedAt: revokedAt, lastUsedAt: lastUsedAt, createdBy: createdBy, createdAt: createdAt}
	k.Restore(version)
	return k
}

func (k *APIKey) ID() string             { return k.id }
func (k *APIKey) RevokedAt() *time.Time  { return k.revokedAt }
func (k *APIKey) TenantID() string       { return k.tenantID }
func (k *APIKey) Name() string           { return k.name }
func (k *APIKey) Prefix() string         { return k.prefix }
func (k *APIKey) Hash() string           { return k.hash }
func (k *APIKey) Scopes() []string       { return append([]string(nil), k.scopes...) }
func (k *APIKey) CreatedBy() string      { return k.createdBy }
func (k *APIKey) Revoked() bool          { return k.revokedAt != nil }
func (k *APIKey) ExpiresAt() *time.Time  { return k.expiresAt }
func (k *APIKey) CreatedAt() time.Time   { return k.createdAt }
func (k *APIKey) LastUsedAt() *time.Time { return k.lastUsedAt }

// Usable reports whether the key may authenticate at time now.
func (k *APIKey) Usable(now time.Time) error {
	if k.revokedAt != nil {
		return ErrKeyExpired
	}
	if k.expiresAt != nil && !now.Before(*k.expiresAt) {
		return ErrKeyExpired
	}
	return nil
}

// HasScope reports whether the key grants scope.
func (k *APIKey) HasScope(scope string) bool {
	for _, s := range k.scopes {
		if s == scope {
			return true
		}
	}
	return false
}

// Revoke permanently disables the key. Revocation is idempotent.
func (k *APIKey) Revoke(now time.Time) {
	if k.revokedAt == nil {
		k.revokedAt = &now
		k.Raise("identity.api_key_revoked", now, map[string]any{"api_key_id": k.id})
	}
}

// Touch records last use.
func (k *APIKey) Touch(now time.Time) { k.lastUsedAt = &now }

// AuthSession records a login session. The raw session token is never stored;
// only its hash is.
type AuthSession struct {
	id        string
	userID    string
	tenantID  string
	tokenHash string
	expiresAt time.Time
	createdAt time.Time
	revokedAt *time.Time
}

// NewAuthSession binds a session to a tenant at login. A session token must
// never be valid without a tenant (or reuse a membership's tenant); the
// application authenticates by looking up (token -> session -> tenant).
func NewAuthSession(userID, tenantID, tokenHash string, expiresAt, now time.Time) (*AuthSession, error) {
	if strings.TrimSpace(userID) == "" || strings.TrimSpace(tenantID) == "" || strings.TrimSpace(tokenHash) == "" {
		return nil, errors.New("identity: user, tenant and token hash are required")
	}
	if !expiresAt.After(now) {
		return nil, errors.New("identity: session expiry must be in the future")
	}
	return &AuthSession{id: idgen.New("ses"), userID: userID, tenantID: tenantID, tokenHash: tokenHash, expiresAt: expiresAt, createdAt: now}, nil
}

// PlatformSession is a session for a platform-admin account. Unlike
// AuthSession it is not bound to a tenant; it only authorizes control-plane
// operations and is rejected by every tenant use case guard.
type PlatformSession struct {
	AuthSession
}

// NewPlatformSession creates a tenant-less session for a platform operator.
func NewPlatformSession(userID, tokenHash string, expiresAt, now time.Time) (*PlatformSession, error) {
	if strings.TrimSpace(userID) == "" || strings.TrimSpace(tokenHash) == "" {
		return nil, errors.New("identity: user and token hash are required")
	}
	if !expiresAt.After(now) {
		return nil, errors.New("identity: session expiry must be in the future")
	}
	return &PlatformSession{AuthSession: AuthSession{id: idgen.New("pses"), userID: userID, tokenHash: tokenHash, expiresAt: expiresAt, createdAt: now}}, nil
}

// RehydratePlatformSession restores a platform session from storage.
func RehydratePlatformSession(id, userID, tokenHash string, expiresAt time.Time, revokedAt *time.Time) (*PlatformSession, error) {
	if strings.TrimSpace(id) == "" || strings.TrimSpace(userID) == "" || strings.TrimSpace(tokenHash) == "" {
		return nil, errors.New("identity: session id, user and token hash are required")
	}
	ps := &PlatformSession{AuthSession: AuthSession{id: id, userID: userID, tokenHash: tokenHash, expiresAt: expiresAt, revokedAt: revokedAt}}
	return ps, nil
}

func (s *AuthSession) ID() string           { return s.id }
func (s *AuthSession) UserID() string       { return s.userID }
func (s *AuthSession) TenantID() string     { return s.tenantID }
func (s *AuthSession) TokenHash() string    { return s.tokenHash }
func (s *AuthSession) ExpiresAt() time.Time { return s.expiresAt }
func (s *AuthSession) Valid(now time.Time) bool {
	return s.revokedAt == nil && now.Before(s.expiresAt)
}
func (s *AuthSession) Revoke(now time.Time) { s.revokedAt = &now }

// String helpers kept for error messages.
func roleName(r Role) string { return fmt.Sprintf("role %q", r) }
