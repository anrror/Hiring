// Package postgres implements the Identity ports on PostgreSQL.
//
// Users are global; memberships, API keys and auth sessions are tenant-scoped
// and protected by RLS. Authentication resolves a credential through the narrow
// SECURITY DEFINER functions from migration 0002, then all tenant-scoped work
// runs inside a tenant transaction.
package postgres

import (
	"context"
	"time"

	domain "github.com/anrror/Hiring/go/internal/identity/domain"
	pgadapter "github.com/anrror/Hiring/go/internal/platform/postgres"
	"github.com/jackc/pgx/v5"
)

type Store struct{ db *pgadapter.DB }

func NewStore(db *pgadapter.DB) *Store { return &Store{db: db} }

// ---- User (global) ----

func (s *Store) SaveUser(ctx context.Context, u *domain.User) error {
	return s.db.WithTx(ctx, func(ctx context.Context, q pgadapter.Querier, _ pgx.Tx) error {
		if u.BaseVersion() <= 1 {
			_, err := q.Exec(ctx, `INSERT INTO users (id, email, name, password_hash, active, mfa_enabled, mfa_secret, platform_admin, created_at)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
				ON CONFLICT (id) DO UPDATE SET name=EXCLUDED.name, password_hash=EXCLUDED.password_hash,
				  active=EXCLUDED.active, mfa_enabled=EXCLUDED.mfa_enabled, mfa_secret=EXCLUDED.mfa_secret, platform_admin=EXCLUDED.platform_admin`,
				u.ID(), u.Email(), u.Name(), u.PasswordHash(), u.Active(), u.MFAEnabled(), nullString(u.MFASecret()), u.IsPlatformAdmin(), u.CreatedAt())
			return err
		}
		_, err := q.Exec(ctx, `UPDATE users SET name=$2, active=$3, mfa_enabled=$4, mfa_secret=$5, platform_admin=$6 WHERE id=$1`,
			u.ID(), u.Name(), u.Active(), u.MFAEnabled(), nullString(u.MFASecret()), u.IsPlatformAdmin())
		return err
	})
}

func (s *Store) FindUserByEmail(ctx context.Context, email string) (*domain.User, error) {
	var out *domain.User
	err := s.db.WithTx(ctx, func(ctx context.Context, q pgadapter.Querier, _ pgx.Tx) error {
		var id, name, passwordHash string
		var active, mfaEnabled, platformAdmin bool
		var mfaSecret *string
		var createdAt time.Time
		err := q.QueryRow(ctx, `SELECT id, name, password_hash, active, mfa_enabled, mfa_secret, platform_admin, created_at FROM users WHERE lower(email)=lower($1)`, email).
			Scan(&id, &name, &passwordHash, &active, &mfaEnabled, &mfaSecret, &platformAdmin, &createdAt)
		if pgadapter.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		out = domain.RehydrateUser(id, email, name, passwordHash, active, mfaEnabled, derefString(mfaSecret), platformAdmin, 1, createdAt)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		return nil, errNotFound()
	}
	return out, nil
}

func (s *Store) FindUserByID(ctx context.Context, id string) (*domain.User, error) {
	var out *domain.User
	err := s.db.WithTx(ctx, func(ctx context.Context, q pgadapter.Querier, _ pgx.Tx) error {
		var email, name, passwordHash string
		var active, mfaEnabled, platformAdmin bool
		var mfaSecret *string
		var createdAt time.Time
		err := q.QueryRow(ctx, `SELECT email, name, password_hash, active, mfa_enabled, mfa_secret, platform_admin, created_at FROM users WHERE id=$1`, id).
			Scan(&email, &name, &passwordHash, &active, &mfaEnabled, &mfaSecret, &platformAdmin, &createdAt)
		if pgadapter.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		out = domain.RehydrateUser(id, email, name, passwordHash, active, mfaEnabled, derefString(mfaSecret), platformAdmin, 1, createdAt)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		return nil, errNotFound()
	}
	return out, nil
}

// ---- Membership (tenant-scoped) ----

func (s *Store) SaveMembership(ctx context.Context, m *domain.Membership) error {
	return s.db.WithTenant(ctx, m.TenantID(), func(ctx context.Context, q pgadapter.Querier) error {
		if m.BaseVersion() <= 1 {
			_, err := q.Exec(ctx, `INSERT INTO memberships (id, tenant_id, user_id, role, active, version, created_at)
				VALUES ($1,$2,$3,$4,$5,1,now())
				ON CONFLICT (id) DO UPDATE SET role=EXCLUDED.role, active=EXCLUDED.active, version=$6`,
				m.ID(), m.TenantID(), m.UserID(), string(m.Role()), m.Active(), m.Version())
			return err
		}
		tag, err := q.Exec(ctx, `UPDATE memberships SET role=$3, active=$4, version=$5 WHERE id=$1 AND tenant_id=$2 AND version=$6`,
			m.ID(), m.TenantID(), string(m.Role()), m.Active(), m.Version(), m.BaseVersion())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return domain.ErrInvalidTransition
		}
		return nil
	})
}

func (s *Store) FindActiveMembership(ctx context.Context, userID, tenantID string) (*domain.Membership, error) {
	var out *domain.Membership
	err := s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		var id, role string
		var active bool
		var version int
		err := q.QueryRow(ctx, `SELECT id, role, active, version FROM memberships WHERE tenant_id=$1 AND user_id=$2 AND active=true`,
			tenantID, userID).Scan(&id, &role, &active, &version)
		if pgadapter.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		out = domain.RehydrateMembership(id, tenantID, userID, domain.Role(role), active, version)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		return nil, errNotFound()
	}
	return out, nil
}

// FindMembershipByID resolves a membership inside one tenant. RLS plus the
// tenant predicate make a membership of another tenant invisible (not found).
func (s *Store) FindMembershipByID(ctx context.Context, tenantID, membershipID string) (*domain.Membership, error) {
	var out *domain.Membership
	err := s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		var id, userID, role string
		var active bool
		var version int
		err := q.QueryRow(ctx, `SELECT id, user_id, role, active, version FROM memberships WHERE tenant_id=$1 AND id=$2`,
			tenantID, membershipID).Scan(&id, &userID, &role, &active, &version)
		if pgadapter.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		out = domain.RehydrateMembership(id, tenantID, userID, domain.Role(role), active, version)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		return nil, errNotFound()
	}
	return out, nil
}

// ListMemberships returns every membership of the tenant, including inactive
// rows. Ordering is deterministic for administration screens.
func (s *Store) ListMemberships(ctx context.Context, tenantID string) ([]*domain.Membership, error) {
	var out []*domain.Membership
	err := s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		rows, err := q.Query(ctx, `SELECT id, user_id, role, active, version FROM memberships WHERE tenant_id=$1 ORDER BY created_at ASC, id ASC`, tenantID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, userID, role string
			var active bool
			var version int
			if err := rows.Scan(&id, &userID, &role, &active, &version); err != nil {
				return err
			}
			out = append(out, domain.RehydrateMembership(id, tenantID, userID, domain.Role(role), active, version))
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ---- API keys (tenant-scoped; automatic auth uses api_key_lookup) ----

func (s *Store) SaveAPIKey(ctx context.Context, k *domain.APIKey) error {
	return s.db.WithTenant(ctx, k.TenantID(), func(ctx context.Context, q pgadapter.Querier) error {
		if k.BaseVersion() <= 1 {
			_, err := q.Exec(ctx, `INSERT INTO api_keys (id, tenant_id, name, prefix, key_hash, scopes, expires_at, revoked_at, last_used_at, created_by, version, created_at)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,1,$11)
				ON CONFLICT (id) DO UPDATE SET revoked_at=EXCLUDED.revoked_at, last_used_at=EXCLUDED.last_used_at, version=$12`,
				k.ID(), k.TenantID(), k.Name(), k.Prefix(), k.Hash(), k.Scopes(), k.ExpiresAt(), k.RevokedAt(), nil, k.CreatedBy(), k.CreatedAt(), k.Version())
			return err
		}
		tag, err := q.Exec(ctx, `UPDATE api_keys SET revoked_at=$3, version=$4 WHERE id=$1 AND tenant_id=$2 AND version=$5`,
			k.ID(), k.TenantID(), k.RevokedAt(), k.Version(), k.BaseVersion())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return domain.ErrInvalidTransition
		}
		return nil
	})
}

// ListAPIKeys returns the tenant's keys. The insert/update policies are not
// involved; tenant_isolation applies because the query runs in WithTenant.
func (s *Store) ListAPIKeys(ctx context.Context, tenantID string) ([]*domain.APIKey, error) {
	var out []*domain.APIKey
	err := s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		rows, err := q.Query(ctx, `SELECT id, name, prefix, key_hash, scopes, expires_at, revoked_at, last_used_at, created_by, version, created_at
			FROM api_keys WHERE tenant_id=$1 ORDER BY created_at DESC`, tenantID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, name, prefix, keyHash, createdBy string
			var scopes []string
			var expiresAt, revokedAt, lastUsedAt *time.Time
			var version int
			var createdAt time.Time
			if err := rows.Scan(&id, &name, &prefix, &keyHash, &scopes, &expiresAt, &revokedAt, &lastUsedAt, &createdBy, &version, &createdAt); err != nil {
				return err
			}
			out = append(out, domain.RehydrateAPIKey(id, tenantID, name, prefix, keyHash, scopes, expiresAt, revokedAt, lastUsedAt, createdBy, version, createdAt))
		}
		return rows.Err()
	})
	return out, err
}

// FindAPIKeyByHash resolves a key through the SECURITY DEFINER function so the
// tenant can be established before opening a tenant transaction.
func (s *Store) FindAPIKeyByHash(ctx context.Context, hash string) (*domain.APIKey, error) {
	var out *domain.APIKey
	err := s.db.WithTx(ctx, func(ctx context.Context, q pgadapter.Querier, _ pgx.Tx) error {
		// The auth_key_hash policy exposes only the row matching the presented
		// hash; RLS stays enforced for every other read.
		if _, err := q.Exec(ctx, "SELECT set_config('app.auth_key_hash', $1, true)", hash); err != nil {
			return err
		}
		var id, tenantID, name, prefix, keyHash, createdBy string
		var scopes []string
		var expiresAt, revokedAt, lastUsedAt *time.Time
		var version int
		var createdAt time.Time
		err := q.QueryRow(ctx, `SELECT id, tenant_id, name, prefix, key_hash, scopes, expires_at, revoked_at, last_used_at, created_by, version, created_at FROM api_keys WHERE key_hash=$1`, hash).
			Scan(&id, &tenantID, &name, &prefix, &keyHash, &scopes, &expiresAt, &revokedAt, &lastUsedAt, &createdBy, &version, &createdAt)
		if pgadapter.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		out = domain.RehydrateAPIKey(id, tenantID, name, prefix, keyHash, scopes, expiresAt, revokedAt, lastUsedAt, createdBy, version, createdAt)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		return nil, errNotFound()
	}
	return out, nil
}

func (s *Store) FindAPIKeyByID(ctx context.Context, id string) (*domain.APIKey, error) {
	// id alone is not enough to establish a tenant transaction; the API key id
	// is globally unique, so resolve tenant first through a lookup by id.
	var tenantID string
	err := s.db.WithTx(ctx, func(ctx context.Context, q pgadapter.Querier, _ pgx.Tx) error {
		if _, err := q.Exec(ctx, "SELECT set_config('app.auth_api_key_id', $1, true)", id); err != nil {
			return err
		}
		return q.QueryRow(ctx, `SELECT tenant_id FROM api_keys WHERE id=$1`, id).Scan(&tenantID)
	})
	if err != nil {
		if pgadapter.IsNoRows(err) {
			return nil, errNotFound()
		}
		return nil, err
	}
	var out *domain.APIKey
	err = s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		var name, prefix, keyHash, createdBy string
		var scopes []string
		var expiresAt, revokedAt, lastUsedAt *time.Time
		var version int
		var createdAt time.Time
		err := q.QueryRow(ctx, `SELECT name, prefix, key_hash, scopes, expires_at, revoked_at, last_used_at, created_by, version, created_at
			FROM api_keys WHERE id=$1 AND tenant_id=$2`, id, tenantID).
			Scan(&name, &prefix, &keyHash, &scopes, &expiresAt, &revokedAt, &lastUsedAt, &createdBy, &version, &createdAt)
		if pgadapter.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		out = domain.RehydrateAPIKey(id, tenantID, name, prefix, keyHash, scopes, expiresAt, revokedAt, lastUsedAt, createdBy, version, createdAt)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		return nil, errNotFound()
	}
	return out, nil
}

// ---- Auth sessions (tenant-scoped; login stores, authenticate uses lookup) ----

func (s *Store) SaveSession(ctx context.Context, sess *domain.AuthSession) error {
	return s.db.WithTenant(ctx, sess.TenantID(), func(ctx context.Context, q pgadapter.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO auth_sessions (id, tenant_id, user_id, token_hash, expires_at, revoked_at, created_at)
			VALUES (gen_random_uuid()::text,$1,$2,$3,$4,$5,$6)
			ON CONFLICT (token_hash) DO NOTHING`,
			sess.TenantID(), sess.UserID(), sess.TokenHash(), sess.ExpiresAt(), nil, time.Now().UTC())
		return err
	})
}

func (s *Store) FindSessionByHash(ctx context.Context, hash string) (*domain.AuthSession, error) {
	var out *domain.AuthSession
	err := s.db.WithTx(ctx, func(ctx context.Context, q pgadapter.Querier, _ pgx.Tx) error {
		// The auth_session_lookup policy exposes only the row matching the
		// presented token hash.
		if _, err := q.Exec(ctx, "SELECT set_config('app.auth_token_hash', $1, true)", hash); err != nil {
			return err
		}
		var id, tenantID, userID string
		var expiresAt time.Time
		var revokedAt *time.Time
		err := q.QueryRow(ctx, `SELECT id, tenant_id, user_id, expires_at, revoked_at FROM auth_sessions WHERE token_hash=$1`, hash).
			Scan(&id, &tenantID, &userID, &expiresAt, &revokedAt)
		if pgadapter.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		s, err := domain.NewAuthSession(userID, tenantID, hash, expiresAt, time.Now().UTC())
		if err != nil {
			return err
		}
		if revokedAt != nil {
			s.Revoke(*revokedAt)
		}
		out = s
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		return nil, errNotFound()
	}
	return out, nil
}

// ---- Platform sessions (not tenant-scoped) ----

// SavePlatformSession inserts a platform operator session. The RLS insert
// policy requires token_hash to equal the transaction-local setting, so the
// adapter sets it first; a session can only be created for the token being
// issued.
func (s *Store) SavePlatformSession(ctx context.Context, sess *domain.PlatformSession) error {
	return s.db.WithTx(ctx, func(ctx context.Context, q pgadapter.Querier, _ pgx.Tx) error {
		if _, err := q.Exec(ctx, "SELECT set_config('app.platform_token_hash', $1, true)", sess.TokenHash()); err != nil {
			return err
		}
		_, err := q.Exec(ctx, `INSERT INTO platform_sessions (id, user_id, token_hash, expires_at, revoked_at, created_at)
			VALUES ($1,$2,$3,$4,$5,$6)`,
			sess.ID(), sess.UserID(), sess.TokenHash(), sess.ExpiresAt(), nil, time.Now().UTC())
		return err
	})
}

// FindPlatformSessionByHash resolves a platform session through the narrow
// SELECT policy keyed by the presented token hash.
func (s *Store) FindPlatformSessionByHash(ctx context.Context, hash string) (*domain.PlatformSession, error) {
	var out *domain.PlatformSession
	err := s.db.WithTx(ctx, func(ctx context.Context, q pgadapter.Querier, _ pgx.Tx) error {
		if _, err := q.Exec(ctx, "SELECT set_config('app.platform_token_hash', $1, true)", hash); err != nil {
			return err
		}
		var id, userID string
		var expiresAt time.Time
		var revokedAt *time.Time
		err := q.QueryRow(ctx, `SELECT id, user_id, expires_at, revoked_at FROM platform_sessions WHERE token_hash=$1`, hash).
			Scan(&id, &userID, &expiresAt, &revokedAt)
		if pgadapter.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		ps, err := domain.RehydratePlatformSession(id, userID, hash, expiresAt, revokedAt)
		if err != nil {
			return err
		}
		out = ps
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		return nil, errNotFound()
	}
	return out, nil
}

// RevokeSession marks a tenant session revoked. The narrow UPDATE policy
// (migration 0014) allows only the row matching the presented token hash.
func (s *Store) RevokeSession(ctx context.Context, tokenHash string, at time.Time) error {
	return s.db.WithTx(ctx, func(ctx context.Context, q pgadapter.Querier, _ pgx.Tx) error {
		if _, err := q.Exec(ctx, "SELECT set_config('app.auth_token_hash', $1, true)", tokenHash); err != nil {
			return err
		}
		_, err := q.Exec(ctx, `UPDATE auth_sessions SET revoked_at = $2 WHERE token_hash = $1 AND revoked_at IS NULL`, tokenHash, at)
		return err
	})
}

// RevokePlatformSession marks a platform session revoked. The narrow UPDATE
// policy (migration 0014) allows only the row matching the token hash.
func (s *Store) RevokePlatformSession(ctx context.Context, tokenHash string, at time.Time) error {
	return s.db.WithTx(ctx, func(ctx context.Context, q pgadapter.Querier, _ pgx.Tx) error {
		if _, err := q.Exec(ctx, "SELECT set_config('app.platform_token_hash', $1, true)", tokenHash); err != nil {
			return err
		}
		_, err := q.Exec(ctx, `UPDATE platform_sessions SET revoked_at = $2 WHERE token_hash = $1 AND revoked_at IS NULL`, tokenHash, at)
		return err
	})
}
func nullString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

type notFound struct{}

func (notFound) Error() string { return "not found" }
func errNotFound() error       { return notFound{} }
