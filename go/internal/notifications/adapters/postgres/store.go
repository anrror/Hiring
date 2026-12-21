// Package postgres implements the Notifications repository on PostgreSQL with
// tenant RLS.
package postgres

import (
	"context"
	"time"

	domain "github.com/anrror/Hiring/go/internal/notifications/domain"
	pgadapter "github.com/anrror/Hiring/go/internal/platform/postgres"
)

type Store struct{ db *pgadapter.DB }

func NewStore(db *pgadapter.DB) *Store { return &Store{db: db} }

// Save inserts a new notification or updates an existing one with optimistic
// locking. All operations run inside a tenant transaction so RLS applies.
func (s *Store) Save(ctx context.Context, tenantID string, n *domain.Notification) error {
	if n == nil || n.TenantID() != tenantID {
		return domain.ErrInvalidInput
	}
	return s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		tag, err := q.Exec(ctx, `INSERT INTO notifications
			(id, tenant_id, channel, template, to_email, subject, body, link, status, ref_type, ref_id, created_by, version, created_at, sent_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)
			ON CONFLICT (id) DO UPDATE SET status=EXCLUDED.status, sent_at=EXCLUDED.sent_at, version=EXCLUDED.version
			WHERE notifications.tenant_id=EXCLUDED.tenant_id AND notifications.version=$16`,
			n.ID(), tenantID, n.Channel(), n.Template(), nullable(n.ToEmail()), n.Subject(), n.Body(), nullable(n.Link()),
			string(n.Status()), nullable(n.RefType()), nullable(n.RefID()), nullable(n.CreatedBy()), n.Version(), n.CreatedAt(), n.SentAt(), n.BaseVersion())
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return domain.ErrVersionConflict
		}
		return nil
	})
}

func (s *Store) FindByID(ctx context.Context, tenantID, id string) (*domain.Notification, error) {
	var out *domain.Notification
	err := s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		var channel, template, subject, body, status string
		var toEmail, link, refType, refID, createdBy *string
		var version int
		var createdAt time.Time
		var sentAt *time.Time
		err := q.QueryRow(ctx, `SELECT channel, template, to_email, subject, body, link, status, ref_type, ref_id, created_by, version, created_at, sent_at
			FROM notifications WHERE id=$1 AND tenant_id=$2`, id, tenantID).
			Scan(&channel, &template, &toEmail, &subject, &body, &link, &status, &refType, &refID, &createdBy, &version, &createdAt, &sentAt)
		if pgadapter.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		out = domain.Rehydrate(id, tenantID, channel, template, deref(toEmail), subject, body, deref(link), domain.Status(status),
			deref(refType), deref(refID), deref(createdBy), version, createdAt, sentAt)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		return nil, domain.ErrNotFound
	}
	return out, nil
}

func (s *Store) List(ctx context.Context, tenantID string, limit int) ([]*domain.Notification, error) {
	var out []*domain.Notification
	err := s.db.WithTenant(ctx, tenantID, func(ctx context.Context, q pgadapter.Querier) error {
		rows, err := q.Query(ctx, `SELECT id, channel, template, to_email, subject, body, link, status, ref_type, ref_id, created_by, version, created_at, sent_at
			FROM notifications WHERE tenant_id=$1 ORDER BY created_at DESC, id DESC LIMIT $2`, tenantID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, channel, template, subject, body, status string
			var toEmail, link, refType, refID, createdBy *string
			var version int
			var createdAt time.Time
			var sentAt *time.Time
			if err := rows.Scan(&id, &channel, &template, &toEmail, &subject, &body, &link, &status, &refType, &refID, &createdBy, &version, &createdAt, &sentAt); err != nil {
				return err
			}
			out = append(out, domain.Rehydrate(id, tenantID, channel, template, deref(toEmail), subject, body, deref(link), domain.Status(status),
				deref(refType), deref(refID), deref(createdBy), version, createdAt, sentAt))
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
