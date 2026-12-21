// Package domain is the Notifications bounded context: a tenant-local,
// append-only outbox of messages (interview invites, consent links, reminders).
// No external delivery provider is wired: notifications are queued with status
// "queued" and a human marks them sent after sending them through the
// configured channel. This mirrors the Node product's local outbox and never
// fabricates a delivery result.
package domain

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anrror/Hiring/go/internal/platform/ddd"
	"github.com/anrror/Hiring/go/internal/platform/idgen"
)

var (
	ErrInvalidInput      = errors.New("notification: invalid input")
	ErrInvalidTransition = errors.New("notification: invalid transition")
	ErrNotFound          = errors.New("notification: not found")
	// ErrVersionConflict is returned by Save when the stored version no longer
	// matches the aggregate's base version (a concurrent mark-sent won).
	ErrVersionConflict = errors.New("notification: version conflict")
)

// Status is the local outbox lifecycle. "sent" is recorded by a human who sent
// the message every other way; the service itself never claims delivery.
type Status string

const (
	StatusQueued Status = "queued"
	StatusSent   Status = "sent"
)

// Channel values. Only the local outbox exists; adding an email/IM provider is
// a new adapter plus a new channel value, never an overridden "queued" here.
const ChannelLocalOutbox = "local_outbox"

// Limits mirror the Node product's caps.
const (
	maxTemplateRunes = 60
	maxSubjectRunes  = 200
	maxBodyRunes     = 4000
	maxLinkRunes     = 500
	maxEmailRunes    = 200
	maxRefRunes      = 64
)

// Notification is one queued message for a tenant. It addresses a recipient by
// email (optional), is rendered from a template, and may reference an aggregate
// (session, application) that the recipient can act on through a link.
type Notification struct {
	ddd.Aggregate
	id        string
	tenantID  string
	channel   string
	template  string
	toEmail   string
	subject   string
	body      string
	link      string
	status    Status
	refType   string
	refID     string
	createdBy string
	createdAt time.Time
	sentAt    *time.Time
}

// NewNotification validates and queues a notification.
func NewNotification(tenantID, template, toEmail, subject, body, link, refType, refID, createdBy string, now time.Time) (*Notification, error) {
	if strings.TrimSpace(tenantID) == "" {
		return nil, fmt.Errorf("%w: tenant required", ErrInvalidInput)
	}
	template = strings.TrimSpace(template)
	if template == "" {
		template = "custom"
	}
	if utf8.RuneCountInString(template) > maxTemplateRunes {
		return nil, fmt.Errorf("%w: template too long", ErrInvalidInput)
	}
	subject = strings.TrimSpace(subject)
	if subject == "" {
		subject = "通知"
	}
	if utf8.RuneCountInString(subject) > maxSubjectRunes {
		return nil, fmt.Errorf("%w: subject too long", ErrInvalidInput)
	}
	body = strings.TrimSpace(body)
	if utf8.RuneCountInString(body) > maxBodyRunes {
		return nil, fmt.Errorf("%w: body too long", ErrInvalidInput)
	}
	toEmail = strings.ToLower(strings.TrimSpace(toEmail))
	if toEmail != "" {
		if utf8.RuneCountInString(toEmail) > maxEmailRunes || !looksLikeEmail(toEmail) {
			return nil, fmt.Errorf("%w: recipient email invalid", ErrInvalidInput)
		}
	}
	link = strings.TrimSpace(link)
	if utf8.RuneCountInString(link) > maxLinkRunes {
		return nil, fmt.Errorf("%w: link too long", ErrInvalidInput)
	}
	refType = strings.TrimSpace(refType)
	refID = strings.TrimSpace(refID)
	if utf8.RuneCountInString(refType) > maxRefRunes || utf8.RuneCountInString(refID) > maxRefRunes {
		return nil, fmt.Errorf("%w: reference too long", ErrInvalidInput)
	}
	n := &Notification{Aggregate: ddd.NewAggregate(), id: idgen.New("ntf"), tenantID: tenantID, channel: ChannelLocalOutbox,
		template: template, toEmail: toEmail, subject: subject, body: body, link: link, status: StatusQueued,
		refType: refType, refID: refID, createdBy: createdBy, createdAt: now}
	n.Raise("notification.queued", now, map[string]any{"notification_id": n.id, "template": template, "ref_type": refType, "ref_id": refID})
	return n, nil
}

// Rehydrate restores a persisted notification without emitting events.
func Rehydrate(id, tenantID, channel, template, toEmail, subject, body, link string, status Status, refType, refID, createdBy string, version int, createdAt time.Time, sentAt *time.Time) *Notification {
	n := &Notification{Aggregate: ddd.NewAggregate(), id: id, tenantID: tenantID, channel: channel, template: template,
		toEmail: toEmail, subject: subject, body: body, link: link, status: status, refType: refType, refID: refID,
		createdBy: createdBy, createdAt: createdAt, sentAt: sentAt}
	n.Restore(version)
	return n
}

func (n *Notification) ID() string           { return n.id }
func (n *Notification) TenantID() string     { return n.tenantID }
func (n *Notification) Channel() string      { return n.channel }
func (n *Notification) Template() string     { return n.template }
func (n *Notification) ToEmail() string      { return n.toEmail }
func (n *Notification) Subject() string      { return n.subject }
func (n *Notification) Body() string         { return n.body }
func (n *Notification) Link() string         { return n.link }
func (n *Notification) Status() Status       { return n.status }
func (n *Notification) RefType() string      { return n.refType }
func (n *Notification) RefID() string        { return n.refID }
func (n *Notification) CreatedBy() string    { return n.createdBy }
func (n *Notification) CreatedAt() time.Time { return n.createdAt }
func (n *Notification) SentAt() *time.Time {
	if n.sentAt == nil {
		return nil
	}
	t := *n.sentAt
	return &t
}

// MarkSent records that a human sent the message. Marking an already-sent
// notification is a no-op (idempotent for retries) with no new event. The
// service never claims delivery itself: "sent" is an operator's assertion.
func (n *Notification) MarkSent(now time.Time) error {
	if n.status == StatusSent {
		return nil
	}
	n.status = StatusSent
	n.sentAt = &now
	n.Raise("notification.sent", now, map[string]any{"notification_id": n.id})
	return nil
}

func looksLikeEmail(s string) bool {
	at := strings.Index(s, "@")
	if at <= 0 || at == len(s)-1 || strings.Contains(s, " ") {
		return false
	}
	dot := strings.LastIndex(s[at+1:], ".")
	return dot > 0 && dot < len(s[at+1:])-1
}
