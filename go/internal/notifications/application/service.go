// Package application holds the Notifications use cases: queueing a local
// outbox message, listing the tenant's notifications, and marking one sent by
// a human. There is no external provider adapter: the service never claims a
// message was delivered.
package application

import (
	"context"
	"errors"
	"strings"
	"time"

	domain "github.com/anrror/Hiring/go/internal/notifications/domain"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/events"
)

// View is the API representation of a notification.
type View struct {
	ID        string     `json:"id"`
	Channel   string     `json:"channel"`
	Template  string     `json:"template"`
	ToEmail   string     `json:"to_email,omitempty"`
	Subject   string     `json:"subject"`
	Body      string     `json:"body"`
	Link      string     `json:"link,omitempty"`
	Status    string     `json:"status"`
	RefType   string     `json:"ref_type,omitempty"`
	RefID     string     `json:"ref_id,omitempty"`
	CreatedBy string     `json:"created_by,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	SentAt    *time.Time `json:"sent_at,omitempty"`
}

// QueueRequest is the application-level payload for a new notification.
type QueueRequest struct {
	Template string
	ToEmail  string
	Subject  string
	Body     string
	Link     string
	RefType  string
	RefID    string
}

// Service implements the Notifications use cases.
type Service struct {
	repo  domain.Repository
	bus   events.Bus
	clock clock.Clock
}

func NewService(repo domain.Repository, clk clock.Clock) *Service {
	if clk == nil {
		clk = clock.System{}
	}
	return &Service{repo: repo, clock: clk}
}

// WithEventBus enables publication of notification domain events. A publish
// failure aborts the use case so the audit trail cannot silently miss an entry.
func (s *Service) WithEventBus(b events.Bus) *Service {
	s.bus = b
	return s
}

func toView(n *domain.Notification) View {
	return View{ID: n.ID(), Channel: n.Channel(), Template: n.Template(), ToEmail: n.ToEmail(),
		Subject: n.Subject(), Body: n.Body(), Link: n.Link(), Status: string(n.Status()),
		RefType: n.RefType(), RefID: n.RefID(), CreatedBy: n.CreatedBy(), CreatedAt: n.CreatedAt(), SentAt: n.SentAt()}
}

func mapDomainErr(err error) error {
	var ae *apperr.Error
	if errors.As(err, &ae) {
		return ae
	}
	switch {
	case errors.Is(err, domain.ErrInvalidInput):
		return apperr.Invalid(err.Error())
	case errors.Is(err, domain.ErrNotFound):
		return apperr.NotFound("notification not found")
	case errors.Is(err, domain.ErrInvalidTransition):
		return apperr.Conflict(err.Error())
	case errors.Is(err, domain.ErrVersionConflict):
		return apperr.Conflict("notification modified concurrently")
	}
	return apperr.Internal(err)
}

func (s *Service) publish(ctx context.Context, tenantID string, n *domain.Notification) error {
	if s.bus == nil {
		n.ClearEvents()
		return nil
	}
	for _, ev := range n.Events() {
		env := events.Envelope{TenantID: tenantID, Name: ev.Name, OccurredAt: ev.OccurredAt, Payload: ev.Payload, Metadata: auth.EventMetadata(ctx)}
		if err := s.bus.Publish(ctx, env); err != nil {
			return apperr.Internal(err)
		}
	}
	n.ClearEvents()
	return nil
}

// List returns the tenant's notifications, newest first. Admins, recruiters
// and auditors may read; interviewers, observers and machine credentials may
// not (parity with the Node product and with the hiring-memory read rule).
func (s *Service) List(ctx context.Context, limit int) ([]View, error) {
	p, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter, auth.RoleAuditor)
	if err != nil {
		return nil, err
	}
	if p.Machine {
		return nil, apperr.Forbidden("api keys cannot read notifications")
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.repo.List(ctx, string(tid), limit)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	out := make([]View, 0, len(rows))
	for _, n := range rows {
		out = append(out, toView(n))
	}
	return out, nil
}

// Get returns one notification of the caller's tenant.
func (s *Service) Get(ctx context.Context, id string) (*View, error) {
	p, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter, auth.RoleAuditor)
	if err != nil {
		return nil, err
	}
	if p.Machine {
		return nil, apperr.Forbidden("api keys cannot read notifications")
	}
	n, err := s.repo.FindByID(ctx, string(tid), id)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	v := toView(n)
	return &v, nil
}

// Queue records a notification in the local outbox (admin/recruiter only).
// The recipient email is optional; the subject is required. The body is never
// copied into audit/event payloads.
func (s *Service) Queue(ctx context.Context, req QueueRequest) (*View, error) {
	p, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	if p.Machine {
		return nil, apperr.Forbidden("api keys cannot queue notifications")
	}
	n, err := domain.NewNotification(string(tid), req.Template, req.ToEmail, req.Subject, req.Body,
		req.Link, req.RefType, req.RefID, p.UserID, s.clock.Now())
	if err != nil {
		return nil, mapDomainErr(err)
	}
	if err := s.repo.Save(ctx, string(tid), n); err != nil {
		return nil, mapDomainErr(err)
	}
	if err := s.publish(ctx, string(tid), n); err != nil {
		return nil, err
	}
	v := toView(n)
	return &v, nil
}

// MarkSent records that a human sent the notification (admin/recruiter only).
// Marking an already-sent notification is idempotent (no second event).
func (s *Service) MarkSent(ctx context.Context, id string) (*View, error) {
	p, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	if p.Machine {
		return nil, apperr.Forbidden("api keys cannot mark notifications sent")
	}
	n, err := s.repo.FindByID(ctx, string(tid), id)
	if err != nil {
		return nil, mapDomainErr(err)
	}
	if err := n.MarkSent(s.clock.Now()); err != nil {
		return nil, mapDomainErr(err)
	}
	if err := s.repo.Save(ctx, string(tid), n); err != nil {
		return nil, mapDomainErr(err)
	}
	if err := s.publish(ctx, string(tid), n); err != nil {
		return nil, err
	}
	v := toView(n)
	return &v, nil
}

// QueueInterviewInvite is the interview-invite composer shared by the invite
// endpoint: it queues an interview_consent_link notification whose body carries
// the candidate consent link, referencing the session. This is the only place
// that formats that message so the HTTP layer and any future workflow agree.
func (s *Service) QueueInterviewInvite(ctx context.Context, req InterviewInviteMessage) (*View, error) {
	subject := "面试邀请：" + req.JobTitle
	if strings.TrimSpace(req.JobTitle) == "" {
		subject = "面试邀请"
	}
	body := "请先阅读并完成候选人知情同意，然后再进行面试：" + req.CandidateLink
	return s.Queue(ctx, QueueRequest{
		Template: "interview_consent_link", ToEmail: req.ToEmail, Subject: subject, Body: body,
		Link: req.CandidateLink, RefType: "session", RefID: req.SessionID,
	})
}

// InterviewInviteMessage carries the fields used to compose an interview invite.
type InterviewInviteMessage struct {
	ToEmail       string
	JobTitle      string
	SessionID     string
	CandidateLink string
}
