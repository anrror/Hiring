// Package application holds Identity use cases: user creation, membership
// management, login/session issuance, API key creation and revocation. It owns
// credential handling; other contexts only receive a verified Principal.
package application

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	domain "github.com/anrror/Hiring/go/internal/identity/domain"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/ddd"
	"github.com/anrror/Hiring/go/internal/platform/events"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
)

// Repos are the persistence ports for the identity context.
type Repos interface {
	SaveUser(ctx context.Context, u *domain.User) error
	FindUserByEmail(ctx context.Context, email string) (*domain.User, error)
	FindUserByID(ctx context.Context, id string) (*domain.User, error)
	SaveMembership(ctx context.Context, m *domain.Membership) error
	FindActiveMembership(ctx context.Context, userID, tenantID string) (*domain.Membership, error)
	// FindMembershipByID resolves a membership within one tenant. A membership
	// of another tenant must be reported as not found, never returned.
	FindMembershipByID(ctx context.Context, tenantID, membershipID string) (*domain.Membership, error)
	// ListMemberships returns every membership of the tenant, including
	// deactivated ones, so administrators can reactivate them.
	ListMemberships(ctx context.Context, tenantID string) ([]*domain.Membership, error)
	SaveAPIKey(ctx context.Context, k *domain.APIKey) error
	FindAPIKeyByHash(ctx context.Context, hash string) (*domain.APIKey, error)
	FindAPIKeyByID(ctx context.Context, id string) (*domain.APIKey, error)
	ListAPIKeys(ctx context.Context, tenantID string) ([]*domain.APIKey, error)
	SaveSession(ctx context.Context, s *domain.AuthSession) error
	FindSessionByHash(ctx context.Context, hash string) (*domain.AuthSession, error)
	SavePlatformSession(ctx context.Context, s *domain.PlatformSession) error
	FindPlatformSessionByHash(ctx context.Context, hash string) (*domain.PlatformSession, error)
	// RevokeSession marks the session with tokenHash as revoked. Lookup is by
	// hash (a narrow policy); the caller must hold the raw token.
	RevokeSession(ctx context.Context, tokenHash string, at time.Time) error
	RevokePlatformSession(ctx context.Context, tokenHash string, at time.Time) error
}

var _ = errors.Is

// Hasher hashes/verifies passwords and tokens. scrypt or argon2id in production.
type Hasher interface {
	HashPassword(password string) (string, error)
	VerifyPassword(password, hash string) bool
}

// TenantDirectory reports a tenant's lifecycle status so Identity can refuse
// access to suspended or closed tenants. It is a narrow port: Identity never
// reads tenant data, only the status. Typical adapters are
// tenant/adapters/postgres and tenant/adapters/memory.
//
// A tenant absent from the directory is treated as active: in PostgreSQL every
// session's tenant is covered by a foreign key to tenants, so absence is not
// possible; in-memory tests may not seed tenant rows.
type TenantDirectory interface {
	TenantStatus(ctx context.Context, tenantID string) (string, error)
}

// Service implements identity use cases.
type Service struct {
	repos    Repos
	hasher   Hasher
	clock    clock.Clock
	tenants  TenantDirectory
	throttle LoginThrottle
	bus      events.Bus
}

// WithEventBus enables publishing identity domain events (membership created,
// role changed, deactivated/reactivated, API key created/revoked) to the
// outbox and from there to the audit chain. Without a bus (unit tests) the
// use cases behave identically but nothing is published.
func (s *Service) WithEventBus(b events.Bus) *Service {
	s.bus = b
	return s
}

// publish sends events from an aggregate and clears them. Identity events are
// tenant-scoped: a membership, API key or tenant user exists inside one
// tenant's audit chain. A publish failure aborts the use case, so the request
// transaction (when enabled) rolls back instead of losing the audit trail.
func (s *Service) publish(ctx context.Context, tenantID string, eventsFrom []ddd.Event) error {
	for _, ev := range eventsFrom {
		if s.bus != nil {
			env := events.Envelope{
				TenantID: tenantID, Name: ev.Name, OccurredAt: ev.OccurredAt, Payload: ev.Payload,
				Metadata: auth.EventMetadata(ctx),
			}
			if err := s.bus.Publish(ctx, env); err != nil {
				return apperr.Internal(err)
			}
		}
	}
	return nil
}

// WithLoginThrottle enables failed-login throttling for tenant and platform
// logins. Without it (unit tests/dev), logins are unlimited.
func (s *Service) WithLoginThrottle(t LoginThrottle) *Service {
	s.throttle = t
	return s
}

// loginThrottleKey hashes the throttle dimension so adapters never hold email
// addresses in clear text. Tenant logins are keyed per (tenant, email); a user
// failing in one tenant must not lock the same email in another.
func loginThrottleKey(scope, tenantID, email string) string {
	return hashToken(scope + "|" + tenantID + "|" + strings.ToLower(strings.TrimSpace(email)))
}

// loginLocked reports an error when the key is currently locked. The message is
// deliberately the same 429 shape for any account; it does not reveal whether
// the account exists.
func (s *Service) loginLocked(ctx context.Context, key string) error {
	if s.throttle == nil {
		return nil
	}
	wait, err := s.throttle.Check(ctx, key, s.clock.Now())
	if err != nil {
		return apperr.Internal(err)
	}
	if wait > 0 {
		seconds := int(wait.Seconds())
		if seconds < 1 {
			seconds = 1
		}
		return apperr.TooManyRequests("too many failed login attempts; try again later").
			WithDetail(map[string]any{"retry_after_seconds": seconds})
	}
	return nil
}

func (s *Service) loginFailed(ctx context.Context, key string) {
	if s.throttle == nil {
		return
	}
	// A throttling storage failure must not mask the credential error; it is
	// surfaced as an internal error only through logs in a later adapter.
	_ = s.throttle.RecordFailure(ctx, key, s.clock.Now())
}

func (s *Service) loginSucceeded(ctx context.Context, key string) {
	if s.throttle == nil {
		return
	}
	_ = s.throttle.Reset(ctx, key)
}

func NewService(repos Repos, hasher Hasher, clk clock.Clock) *Service {
	if clk == nil {
		clk = clock.System{}
	}
	return &Service{repos: repos, hasher: hasher, clock: clk}
}

// WithTenantDirectory enables tenant lifecycle enforcement (suspended/closed
// tenants cannot log in, authenticate or use API keys). Without it, Identity
// performs no tenant status check — intended only for tests/dev.
func (s *Service) WithTenantDirectory(d TenantDirectory) *Service {
	s.tenants = d
	return s
}

// tenantActive returns an error when the tenant exists and is not active.
func (s *Service) tenantActive(ctx context.Context, tenantID string) error {
	if s.tenants == nil || strings.TrimSpace(tenantID) == "" {
		return nil
	}
	status, err := s.tenants.TenantStatus(ctx, tenantID)
	if err != nil || status == "" {
		// Directory failure must not silently grant access when a status was
		// expected, but a missing row (status == "") is treated as active for
		// adapters that do not seed tenant metadata.
		if err != nil {
			return apperr.Internal(err)
		}
		return nil
	}
	if status == "active" {
		return nil
	}
	return apperr.New("TENANT_UNAVAILABLE", "tenant is "+status, 403)
}

// BootstrapTenant creates the first admin user and membership for a tenant.
// It is a control-plane operation; in production it runs through provisioning,
// not an unauthenticated public endpoint.
func (s *Service) BootstrapTenant(ctx context.Context, req BootstrapRequest) (*UserView, error) {
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if existing, err := s.repos.FindUserByEmail(ctx, email); err == nil && existing != nil {
		return nil, apperr.Conflict("user already exists")
	}
	hash, err := s.hasher.HashPassword(req.Password)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	u, err := domain.NewUser(email, req.Name, hash, s.clock.Now())
	if err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	if err := s.repos.SaveUser(ctx, u); err != nil {
		return nil, apperr.Internal(err)
	}
	m, err := domain.NewMembership(req.TenantID, u.ID(), domain.RoleAdmin, s.clock.Now())
	if err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	if err := s.repos.SaveMembership(ctx, m); err != nil {
		return nil, apperr.Internal(err)
	}
	return &UserView{ID: u.ID(), Email: u.Email(), Name: u.Name()}, nil
}

// CreateMember adds a user to the caller's tenant with a role. Only tenant
// admins may add members.
func (s *Service) CreateMember(ctx context.Context, req CreateMemberRequest) (*UserView, error) {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin)
	if err != nil {
		return nil, err
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if existing, _ := s.repos.FindUserByEmail(ctx, email); existing != nil {
		return nil, apperr.Conflict("user already exists")
	}
	hash, err := s.hasher.HashPassword(req.Password)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	u, err := domain.NewUser(email, req.Name, hash, s.clock.Now())
	if err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	if err := s.repos.SaveUser(ctx, u); err != nil {
		return nil, apperr.Internal(err)
	}
	m, err := domain.NewMembership(string(tid), u.ID(), domain.Role(req.Role), s.clock.Now())
	if err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	if err := s.repos.SaveMembership(ctx, m); err != nil {
		return nil, apperr.Internal(err)
	}
	// Publish only the membership event (tenant-scoped). The user row is global
	// identity; audit readers care about who joined this tenant with which role.
	if err := s.publish(ctx, string(tid), m.Events()); err != nil {
		return nil, err
	}
	m.ClearEvents()
	u.ClearEvents()
	return &UserView{ID: u.ID(), Email: u.Email(), Name: u.Name(), Role: req.Role, TenantID: string(tid)}, nil
}

// MemberView is the administrative view of a tenant membership. It never
// includes password hashes, MFA secrets or session material.
type MemberView struct {
	MembershipID string `json:"membership_id"`
	UserID       string `json:"user_id"`
	Email        string `json:"email"`
	Name         string `json:"name"`
	Role         string `json:"role"`
	Active       bool   `json:"active"`
}

// ListMembers returns the callers' tenant memberships (including deactivated)
// with the joined user's display fields. Admins and recruiters may list; other
// roles see only themselves.
func (s *Service) ListMembers(ctx context.Context) ([]MemberView, error) {
	p, tid, err := auth.Guard(ctx)
	if err != nil {
		return nil, err
	}
	members, err := s.repos.ListMemberships(ctx, string(tid))
	if err != nil {
		return nil, apperr.Internal(err)
	}
	selfOnly := p.Role != auth.RoleAdmin && p.Role != auth.RoleRecruiter
	out := make([]MemberView, 0, len(members))
	for _, m := range members {
		if selfOnly && m.UserID() != p.UserID {
			continue
		}
		u, uerr := s.repos.FindUserByID(ctx, m.UserID())
		if uerr != nil || u == nil {
			continue
		}
		out = append(out, MemberView{
			MembershipID: m.ID(), UserID: u.ID(), Email: u.Email(), Name: u.Name(),
			Role: string(m.Role()), Active: m.Active(),
		})
	}
	return out, nil
}

// memberForAction loads a membership in the caller's tenant after an admin
// check. A membership belonging to another tenant is reported as not found.
func (s *Service) memberForAction(ctx context.Context) (auth.Principal, tenant.ID, error) {
	p, tid, err := auth.Guard(ctx, auth.RoleAdmin)
	if err != nil {
		return auth.Principal{}, "", err
	}
	return p, tid, nil
}

// loadMembership fetches a membership, mapping not-found to 404.
func (s *Service) loadMembership(ctx context.Context, tid tenant.ID, membershipID string) (*domain.Membership, error) {
	m, err := s.repos.FindMembershipByID(ctx, string(tid), membershipID)
	if err != nil || m == nil {
		return nil, apperr.NotFound("membership not found")
	}
	return m, nil
}

// wouldRemoveLastAdmin reports whether the change would leave the tenant with
// no active admin. It returns an error naming the invariant so the caller gets
// 409 instead of locking the tenant out of its own control plane.
func (s *Service) wouldRemoveLastAdmin(ctx context.Context, tid string, target *domain.Membership) (bool, error) {
	// Only an active admin that is being demoted or deactivated can remove the
	// last admin.
	if target.Role() != domain.RoleAdmin || !target.Active() {
		return false, nil
	}
	members, err := s.repos.ListMemberships(ctx, tid)
	if err != nil {
		return false, apperr.Internal(err)
	}
	for _, m := range members {
		if m.ID() != target.ID() && m.Active() && m.Role() == domain.RoleAdmin {
			return false, nil
		}
	}
	return true, nil
}

// ChangeMemberRole changes a tenant member's role. Only admins may do it; the
// tenant must keep at least one active admin.
func (s *Service) ChangeMemberRole(ctx context.Context, membershipID, role string) (*MemberView, error) {
	_, tid, err := s.memberForAction(ctx)
	if err != nil {
		return nil, err
	}
	m, err := s.loadMembership(ctx, tid, membershipID)
	if err != nil {
		return nil, err
	}
	newRole := domain.Role(role)
	if !newRole.Valid() {
		return nil, apperr.Invalid("invalid role")
	}
	if newRole != domain.RoleAdmin {
		last, err := s.wouldRemoveLastAdmin(ctx, string(tid), m)
		if err != nil {
			return nil, err
		}
		if last {
			return nil, apperr.Conflict("cannot remove the last active admin")
		}
	}
	if err := m.ChangeRole(newRole, s.clock.Now()); err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	if err := s.repos.SaveMembership(ctx, m); err != nil {
		return nil, mapMemberErr(err)
	}
	if err := s.publish(ctx, string(tid), m.Events()); err != nil {
		return nil, err
	}
	m.ClearEvents()
	return s.memberView(ctx, m)
}

// DeactivateMember disables a member's tenant access (the user row stays for
// audit history). An admin cannot deactivate themselves, and the tenant must
// keep at least one active admin. Existing sessions stop working on the next
// request because authentication re-reads the membership.
func (s *Service) DeactivateMember(ctx context.Context, membershipID string) (*MemberView, error) {
	p, tid, err := s.memberForAction(ctx)
	if err != nil {
		return nil, err
	}
	m, err := s.loadMembership(ctx, tid, membershipID)
	if err != nil {
		return nil, err
	}
	if m.UserID() == p.UserID {
		return nil, apperr.Conflict("an admin cannot deactivate their own membership")
	}
	last, err := s.wouldRemoveLastAdmin(ctx, string(tid), m)
	if err != nil {
		return nil, err
	}
	if last {
		return nil, apperr.Conflict("cannot deactivate the last active admin")
	}
	if err := m.Deactivate(s.clock.Now()); err != nil {
		return nil, mapMemberErr(err)
	}
	if err := s.repos.SaveMembership(ctx, m); err != nil {
		return nil, mapMemberErr(err)
	}
	if err := s.publish(ctx, string(tid), m.Events()); err != nil {
		return nil, err
	}
	m.ClearEvents()
	return s.memberView(ctx, m)
}

// ReactivateMember restores a deactivated membership.
func (s *Service) ReactivateMember(ctx context.Context, membershipID string) (*MemberView, error) {
	_, tid, err := s.memberForAction(ctx)
	if err != nil {
		return nil, err
	}
	m, err := s.loadMembership(ctx, tid, membershipID)
	if err != nil {
		return nil, err
	}
	if err := m.Reactivate(s.clock.Now()); err != nil {
		return nil, mapMemberErr(err)
	}
	if err := s.repos.SaveMembership(ctx, m); err != nil {
		return nil, mapMemberErr(err)
	}
	if err := s.publish(ctx, string(tid), m.Events()); err != nil {
		return nil, err
	}
	m.ClearEvents()
	return s.memberView(ctx, m)
}

// memberView returns the administrative view for a membership, joining the
// user's display fields.
func (s *Service) memberView(ctx context.Context, m *domain.Membership) (*MemberView, error) {
	u, err := s.repos.FindUserByID(ctx, m.UserID())
	if err != nil || u == nil {
		return nil, apperr.NotFound("user not found")
	}
	return &MemberView{MembershipID: m.ID(), UserID: u.ID(), Email: u.Email(), Name: u.Name(), Role: string(m.Role()), Active: m.Active()}, nil
}

func mapMemberErr(err error) error {
	if errors.Is(err, domain.ErrInvalidTransition) {
		return apperr.Conflict(err.Error())
	}
	return apperr.Internal(err)
}

// Login verifies credentials and issues a session token. The raw token is
// returned once; only its SHA-256 hash is persisted. Accounts with MFA enabled
// must supply the current code through LoginWithCode; this entry point treats
// the code as empty and therefore fails closed for such accounts.
func (s *Service) Login(ctx context.Context, email, password, tenantID string) (*LoginResult, error) {
	return s.LoginWithCode(ctx, email, password, tenantID, "")
}

// LoginWithCode is Login with an optional TOTP code. When the account has MFA
// enabled, a missing code is 401 MFA_REQUIRED and a wrong code is 401
// MFA_INVALID; both count as failed attempts for the login throttle so a
// 6-digit code cannot be brute-forced.
func (s *Service) LoginWithCode(ctx context.Context, email, password, tenantID, code string) (*LoginResult, error) {
	throttleKey := loginThrottleKey("tenant", tenantID, email)
	if err := s.loginLocked(ctx, throttleKey); err != nil {
		return nil, err
	}
	u, err := s.repos.FindUserByEmail(ctx, strings.ToLower(strings.TrimSpace(email)))
	if err != nil || u == nil {
		// Same error for unknown user and wrong password to avoid enumeration.
		s.loginFailed(ctx, throttleKey)
		return nil, apperr.Unauthenticated("invalid credentials")
	}
	if !u.Active() {
		s.loginFailed(ctx, throttleKey)
		return nil, apperr.Unauthenticated("invalid credentials")
	}
	// Platform operators are not tenant members; a platform account must not
	// obtain a tenant session through the tenant login path.
	if u.IsPlatformAdmin() {
		s.loginFailed(ctx, throttleKey)
		return nil, apperr.Unauthenticated("invalid credentials")
	}
	if !s.hasher.VerifyPassword(password, u.PasswordHash()) {
		s.loginFailed(ctx, throttleKey)
		return nil, apperr.Unauthenticated("invalid credentials")
	}
	// Two-step login: a user who enabled MFA must prove possession of the
	// device. Checked after the password so an unauthenticated caller cannot
	// learn whether an account has MFA enabled.
	if u.MFAEnabled() {
		if strings.TrimSpace(code) == "" {
			s.loginFailed(ctx, throttleKey)
			return nil, apperr.New("MFA_REQUIRED", "this account requires a two-step verification code", 401)
		}
		if !verifyTOTP(u.MFASecret(), code, s.clock.Now()) {
			s.loginFailed(ctx, throttleKey)
			return nil, apperr.New("MFA_INVALID", "invalid two-step verification code", 401)
		}
	}
	m, err := s.repos.FindActiveMembership(ctx, u.ID(), tenantID)
	if err != nil || m == nil {
		s.loginFailed(ctx, throttleKey)
		return nil, apperr.Forbidden("no active membership in tenant")
	}
	if err := s.tenantActive(ctx, tenantID); err != nil {
		return nil, err
	}
	raw, hash, err := newToken("ios_ses")
	if err != nil {
		return nil, apperr.Internal(err)
	}
	sess, err := domain.NewAuthSession(u.ID(), m.TenantID(), hash, s.clock.Now().Add(12*time.Hour), s.clock.Now())
	if err != nil {
		return nil, apperr.Internal(err)
	}
	if err := s.repos.SaveSession(ctx, sess); err != nil {
		return nil, apperr.Internal(err)
	}
	s.loginSucceeded(ctx, throttleKey)
	return &LoginResult{
		Token: raw,
		User:  UserView{ID: u.ID(), Email: u.Email(), Name: u.Name(), Role: string(m.Role()), TenantID: tenantID},
	}, nil
}

// Authenticate resolves a raw session token into a Principal plus tenant id.
// Transport calls this on each request; it never accepts a tenant from a header.
func (s *Service) Authenticate(ctx context.Context, rawToken string) (auth.Principal, error) {
	if strings.TrimSpace(rawToken) == "" {
		return auth.Principal{}, apperr.Unauthenticated("missing session token")
	}
	hash := hashToken(rawToken)
	sess, err := s.repos.FindSessionByHash(ctx, hash)
	if err != nil || sess == nil || !sess.Valid(s.clock.Now()) {
		return auth.Principal{}, apperr.Unauthenticated("invalid or expired session")
	}
	u, err := s.repos.FindUserByID(ctx, sess.UserID())
	if err != nil || u == nil || !u.Active() {
		return auth.Principal{}, apperr.Unauthenticated("invalid session user")
	}
	if sess.TenantID() == "" {
		return auth.Principal{}, apperr.Unauthenticated("session has no tenant")
	}
	return auth.Principal{UserID: u.ID(), TenantID: tenant.ID(sess.TenantID())}, nil
}

// AuthenticateAsTenant combines session validation with membership lookup.
func (s *Service) AuthenticateAsTenant(ctx context.Context, rawToken, tenantID string) (auth.Principal, error) {
	base, err := s.Authenticate(ctx, rawToken)
	if err != nil {
		return auth.Principal{}, err
	}
	if tenantID != "" && string(base.TenantID) != tenantID {
		return auth.Principal{}, apperr.Forbidden("session does not belong to requested tenant")
	}
	m, err := s.repos.FindActiveMembership(ctx, base.UserID, string(base.TenantID))
	if err != nil || m == nil {
		return auth.Principal{}, apperr.Forbidden("no active membership in tenant")
	}
	if err := s.tenantActive(ctx, string(base.TenantID)); err != nil {
		return auth.Principal{}, err
	}
	return auth.Principal{UserID: base.UserID, TenantID: base.TenantID, Membership: m.ID(), Role: auth.Role(m.Role())}, nil
}

// RevokeSession invalidates the tenant session identified by rawToken. Logout
// calls this so a copied cookie stops working immediately, instead of remaining
// valid until its expiry. Unknown or already-revoked tokens are a no-op.
func (s *Service) RevokeSession(ctx context.Context, rawToken string) error {
	if strings.TrimSpace(rawToken) == "" {
		return nil
	}
	return s.repos.RevokeSession(ctx, hashToken(rawToken), s.clock.Now())
}

// RevokePlatformSession invalidates a platform operator session by raw token.
func (s *Service) RevokePlatformSession(ctx context.Context, rawToken string) error {
	if strings.TrimSpace(rawToken) == "" {
		return nil
	}
	return s.repos.RevokePlatformSession(ctx, hashToken(rawToken), s.clock.Now())
}

// Logout is a use case alias for RevokeSession.
func (s *Service) Logout(ctx context.Context, rawToken string) error {
	return s.RevokeSession(ctx, rawToken)
}

// CreateAPIKey issues a machine key; the raw value is shown once. Every scope
// must be in the published catalog so a key cannot carry meaningless or
// over-broad authority.
func (s *Service) CreateAPIKey(ctx context.Context, name string, scopes []string, ttl time.Duration) (*APIKeyResult, error) {
	p, tid, err := auth.Guard(ctx, auth.RoleAdmin)
	if err != nil {
		return nil, err
	}
	for _, scope := range scopes {
		if !auth.IsKnownScope(strings.TrimSpace(scope)) {
			return nil, apperr.Invalid("unknown API key scope: " + scope)
		}
	}
	raw, hash, err := newToken("ios_key")
	if err != nil {
		return nil, apperr.Internal(err)
	}
	var expires *time.Time
	if ttl > 0 {
		t := s.clock.Now().Add(ttl)
		expires = &t
	}
	k, err := domain.NewAPIKey(string(tid), name, raw[:10], hash, p.UserID, scopes, expires, s.clock.Now())
	if err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	if err := s.repos.SaveAPIKey(ctx, k); err != nil {
		return nil, apperr.Internal(err)
	}
	if err := s.publish(ctx, string(tid), k.Events()); err != nil {
		return nil, err
	}
	k.ClearEvents()
	return &APIKeyResult{ID: k.ID(), Name: k.Name(), RawKey: raw, Prefix: k.Prefix()}, nil
}

// APIKeyView is the safe presentation of an API key: the hash is never shown.
type APIKeyView struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	Scopes     []string   `json:"scopes"`
	Revoked    bool       `json:"revoked"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
}

// ListAPIKeys returns the caller tenant's API keys (admin only). It is a
// management view: keys are listed with their prefix, never the raw value.
func (s *Service) ListAPIKeys(ctx context.Context) ([]APIKeyView, error) {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin)
	if err != nil {
		return nil, err
	}
	keys, err := s.repos.ListAPIKeys(ctx, string(tid))
	if err != nil {
		return nil, apperr.Internal(err)
	}
	out := make([]APIKeyView, 0, len(keys))
	for _, k := range keys {
		out = append(out, toAPIKeyView(k))
	}
	return out, nil
}

func toAPIKeyView(k *domain.APIKey) APIKeyView {
	return APIKeyView{
		ID: k.ID(), Name: k.Name(), Prefix: k.Prefix(), Scopes: k.Scopes(), Revoked: k.Revoked(),
		ExpiresAt: k.ExpiresAt(), LastUsedAt: k.LastUsedAt(), CreatedAt: k.CreatedAt(),
	}
}

// AuthenticateAPIKey resolves a raw key into a scoped Principal.
func (s *Service) AuthenticateAPIKey(ctx context.Context, raw string) (auth.Principal, error) {
	if strings.TrimSpace(raw) == "" {
		return auth.Principal{}, apperr.Unauthenticated("missing api key")
	}
	k, err := s.repos.FindAPIKeyByHash(ctx, hashToken(raw))
	if err != nil || k == nil {
		return auth.Principal{}, apperr.Unauthenticated("invalid api key")
	}
	if err := k.Usable(s.clock.Now()); err != nil {
		return auth.Principal{}, apperr.Unauthenticated("api key expired or revoked")
	}
	if err := s.tenantActive(ctx, k.TenantID()); err != nil {
		return auth.Principal{}, err
	}
	k.Touch(s.clock.Now())
	// Machine principals are marked explicitly. Their authority is the scope
	// list; transports enforce it and never grant admin-only actions to a key.
	return auth.Principal{UserID: "apikey:" + k.ID(), TenantID: tenant.ID(k.TenantID()), Membership: k.ID(), Role: auth.RoleRecruiter, Machine: true, Scopes: k.Scopes()}, nil
}

// RevokeAPIKey revokes a tenant's key. Keys are looked up by id within the
// caller's tenant; the repository must scope by tenant and return not found
// for another tenant's key.
func (s *Service) RevokeAPIKey(ctx context.Context, keyID string) error {
	p, tid, err := auth.Guard(ctx, auth.RoleAdmin)
	if err != nil {
		return err
	}
	k, err := s.repos.FindAPIKeyByID(ctx, keyID)
	if err != nil || k == nil || k.TenantID() != string(tid) {
		return apperr.NotFound("api key not found")
	}
	k.Revoke(s.clock.Now())
	if err := s.repos.SaveAPIKey(ctx, k); err != nil {
		return apperr.Internal(err)
	}
	if err := s.publish(ctx, string(tid), k.Events()); err != nil {
		return err
	}
	k.ClearEvents()
	_ = p
	return nil
}

// BootstrapPlatformAdmin creates the first platform operator account. Like
// BootstrapTenant it is a control-plane provisioning operation and must not be
// exposed as an unauthenticated HTTP endpoint.
func (s *Service) BootstrapPlatformAdmin(ctx context.Context, email, name, password string) (*UserView, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if existing, err := s.repos.FindUserByEmail(ctx, email); err == nil && existing != nil {
		return nil, apperr.Conflict("user already exists")
	}
	hash, err := s.hasher.HashPassword(password)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	u, err := domain.NewUser(email, name, hash, s.clock.Now())
	if err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	if err := u.GrantPlatformAdmin(s.clock.Now()); err != nil {
		return nil, apperr.Internal(err)
	}
	if err := s.repos.SaveUser(ctx, u); err != nil {
		return nil, apperr.Internal(err)
	}
	return &UserView{ID: u.ID(), Email: u.Email(), Name: u.Name(), PlatformAdmin: true}, nil
}

// LoginPlatform authenticates a platform operator. Platform admins have no
// tenant membership and cannot use tenant login. The raw token is returned
// once; only its hash is persisted.
func (s *Service) LoginPlatform(ctx context.Context, email, password string) (*LoginResult, error) {
	throttleKey := loginThrottleKey("platform", "", email)
	if err := s.loginLocked(ctx, throttleKey); err != nil {
		return nil, err
	}
	u, err := s.repos.FindUserByEmail(ctx, strings.ToLower(strings.TrimSpace(email)))
	if err != nil || u == nil || !u.Active() || !s.hasher.VerifyPassword(password, u.PasswordHash()) {
		s.loginFailed(ctx, throttleKey)
		return nil, apperr.Unauthenticated("invalid credentials")
	}
	if !u.IsPlatformAdmin() {
		s.loginFailed(ctx, throttleKey)
		return nil, apperr.Unauthenticated("invalid credentials")
	}
	raw, hash, err := newToken("ios_plat")
	if err != nil {
		return nil, apperr.Internal(err)
	}
	sess, err := domain.NewPlatformSession(u.ID(), hash, s.clock.Now().Add(8*time.Hour), s.clock.Now())
	if err != nil {
		return nil, apperr.Internal(err)
	}
	if err := s.repos.SavePlatformSession(ctx, sess); err != nil {
		return nil, apperr.Internal(err)
	}
	s.loginSucceeded(ctx, throttleKey)
	return &LoginResult{
		Token: raw,
		User:  UserView{ID: u.ID(), Email: u.Email(), Name: u.Name(), PlatformAdmin: true},
	}, nil
}

// AuthenticatePlatform resolves a platform session token into a Principal with
// PlatformAdmin set and no tenant. It must be rejected by auth.Guard for tenant
// use cases (which it is) and accepted only by auth.PlatformGuard.
func (s *Service) AuthenticatePlatform(ctx context.Context, rawToken string) (auth.Principal, error) {
	if strings.TrimSpace(rawToken) == "" {
		return auth.Principal{}, apperr.Unauthenticated("missing session token")
	}
	sess, err := s.repos.FindPlatformSessionByHash(ctx, hashToken(rawToken))
	if err != nil || sess == nil || !sess.Valid(s.clock.Now()) {
		return auth.Principal{}, apperr.Unauthenticated("invalid or expired platform session")
	}
	u, err := s.repos.FindUserByID(ctx, sess.UserID())
	if err != nil || u == nil || !u.Active() || !u.IsPlatformAdmin() {
		return auth.Principal{}, apperr.Unauthenticated("invalid platform session user")
	}
	return auth.Principal{UserID: u.ID(), PlatformAdmin: true}, nil
}

// ---- helpers ----

func newToken(prefix string) (string, string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", "", err
	}
	raw := prefix + "_" + hex.EncodeToString(buf)
	return raw, hashToken(raw), nil
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// SimpleHasher is a development-only hasher. It does NOT meet production
// password storage requirements; swap for scrypt/argon2id before production.
type SimpleHasher struct{}

func (SimpleHasher) HashPassword(password string) (string, error) {
	if len(password) < 8 {
		return "", errors.New("identity: password must be at least 8 characters")
	}
	sum := sha256.Sum256([]byte("dev-salt:" + password))
	return "dev$" + hex.EncodeToString(sum[:]), nil
}

func (SimpleHasher) VerifyPassword(password, hash string) bool {
	h, err := (SimpleHasher{}).HashPassword(password)
	if err != nil {
		return false
	}
	return h == hash
}

type BootstrapRequest struct {
	TenantID string
	Email    string
	Name     string
	Password string
}

type CreateMemberRequest struct {
	Email    string
	Name     string
	Password string
	Role     string
}

type LoginResult struct {
	Token string   `json:"token"`
	User  UserView `json:"user"`
}

type UserView struct {
	ID            string `json:"id"`
	Email         string `json:"email"`
	Name          string `json:"name"`
	Role          string `json:"role,omitempty"`
	TenantID      string `json:"tenant_id,omitempty"`
	PlatformAdmin bool   `json:"platform_admin,omitempty"`
}

type APIKeyResult struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	RawKey string `json:"raw_key"`
	Prefix string `json:"prefix"`
}
