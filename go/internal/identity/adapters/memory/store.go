// Package memory is an in-memory adapter for the Identity ports. It exists for
// local runs and tests; it reproduces the tenant-scoping contract of the
// PostgreSQL adapter (other tenant's rows are not returned).
package memory

import (
	"context"
	"strings"
	"sync"
	"time"

	domain "github.com/anrror/Hiring/go/internal/identity/domain"
)

type Store struct {
	mu               sync.RWMutex
	users            map[string]*domain.User                  // id -> user
	byEmail          map[string]string                        // email -> id
	memberships      map[string]map[string]*domain.Membership // tenant -> id -> membership
	keys             map[string]*domain.APIKey                // id -> key
	keyByHash        map[string]string                        // hash -> id
	sessions         map[string]*domain.AuthSession           // hash -> session
	platformSessions map[string]*domain.PlatformSession       // hash -> platform session
}

func NewStore() *Store {
	return &Store{
		users:       map[string]*domain.User{},
		byEmail:     map[string]string{},
		memberships: map[string]map[string]*domain.Membership{},
		keys:        map[string]*domain.APIKey{},
		keyByHash:   map[string]string{},
		sessions:    map[string]*domain.AuthSession{},
	}
}

func (s *Store) SaveUser(_ context.Context, u *domain.User) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.users[u.ID()] = u
	s.byEmail[strings.ToLower(u.Email())] = u.ID()
	return nil
}

func (s *Store) FindUserByEmail(_ context.Context, email string) (*domain.User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	id := s.byEmail[strings.ToLower(strings.TrimSpace(email))]
	if id == "" {
		return nil, errNotFound()
	}
	if u := s.users[id]; u != nil {
		return u, nil
	}
	return nil, errNotFound()
}

func (s *Store) FindUserByID(_ context.Context, id string) (*domain.User, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if u := s.users[id]; u != nil {
		return u, nil
	}
	return nil, errNotFound()
}

func (s *Store) SaveMembership(_ context.Context, m *domain.Membership) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.memberships[m.TenantID()] == nil {
		s.memberships[m.TenantID()] = map[string]*domain.Membership{}
	}
	s.memberships[m.TenantID()][m.ID()] = m
	return nil
}

func (s *Store) FindActiveMembership(_ context.Context, userID, tenantID string) (*domain.Membership, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, m := range s.memberships[tenantID] {
		if m.UserID() == userID && m.Active() {
			return m, nil
		}
	}
	return nil, errNotFound()
}

// FindMembershipByID resolves one membership inside the tenant. A membership
// of another tenant is reported as not found.
func (s *Store) FindMembershipByID(_ context.Context, tenantID, membershipID string) (*domain.Membership, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if m := s.memberships[tenantID][membershipID]; m != nil {
		return m, nil
	}
	return nil, errNotFound()
}

// ListMemberships returns every membership of the tenant, including inactive
// ones (administrators need to reactivate them).
func (s *Store) ListMemberships(_ context.Context, tenantID string) ([]*domain.Membership, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*domain.Membership, 0, len(s.memberships[tenantID]))
	for _, m := range s.memberships[tenantID] {
		out = append(out, m)
	}
	return out, nil
}

// ListAPIKeys returns all keys of the tenant. The caller is already authorized
// (admin) and the store is scoped by tenant.
func (s *Store) ListAPIKeys(_ context.Context, tenantID string) ([]*domain.APIKey, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*domain.APIKey, 0)
	for _, k := range s.keys {
		if k.TenantID() == tenantID {
			out = append(out, k)
		}
	}
	return out, nil
}

func (s *Store) SaveAPIKey(_ context.Context, k *domain.APIKey) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keys[k.ID()] = k
	s.keyByHash[k.Hash()] = k.ID()
	return nil
}

func (s *Store) FindAPIKeyByHash(_ context.Context, hash string) (*domain.APIKey, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	id := s.keyByHash[hash]
	if id == "" {
		return nil, errNotFound()
	}
	if k := s.keys[id]; k != nil {
		return k, nil
	}
	return nil, errNotFound()
}

func (s *Store) FindAPIKeyByID(_ context.Context, id string) (*domain.APIKey, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if k := s.keys[id]; k != nil {
		return k, nil
	}
	return nil, errNotFound()
}

// SavePlatformSession stores a platform operator session by token hash.
func (s *Store) SavePlatformSession(_ context.Context, sess *domain.PlatformSession) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.platformSessions == nil {
		s.platformSessions = map[string]*domain.PlatformSession{}
	}
	s.platformSessions[sess.TokenHash()] = sess
	return nil
}

// FindPlatformSessionByHash resolves a platform session by token hash.
func (s *Store) FindPlatformSessionByHash(_ context.Context, hash string) (*domain.PlatformSession, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if sess := s.platformSessions[hash]; sess != nil {
		return sess, nil
	}
	return nil, errNotFound()
}

// RevokeSession marks the tenant session with tokenHash as revoked.
func (s *Store) RevokeSession(_ context.Context, tokenHash string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess := s.sessions[tokenHash]; sess != nil {
		sess.Revoke(at)
	}
	return nil
}

// RevokePlatformSession marks the platform session with tokenHash as revoked.
func (s *Store) RevokePlatformSession(_ context.Context, tokenHash string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess := s.platformSessions[tokenHash]; sess != nil {
		sess.Revoke(at)
	}
	return nil
}
func (s *Store) SaveSession(_ context.Context, sess *domain.AuthSession) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[sess.TokenHash()] = sess
	return nil
}

func (s *Store) FindSessionByHash(_ context.Context, hash string) (*domain.AuthSession, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if sess := s.sessions[hash]; sess != nil {
		return sess, nil
	}
	return nil, errNotFound()
}

// errNotFound is an internal error; the application maps repository errors to
// AppError itself. It matches no tenant data leak.
type notFound struct{}

func (notFound) Error() string { return "not found" }
func errNotFound() error       { return notFound{} }
