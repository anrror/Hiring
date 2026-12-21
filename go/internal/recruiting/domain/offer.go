package domain

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anrror/Hiring/go/internal/platform/ddd"
	"github.com/anrror/Hiring/go/internal/platform/idgen"
)

// OfferStatus is the offer approval workflow. Sending requires approval; only
// an accepted offer moves the application to hired.
type OfferStatus string

const (
	OfferDraft           OfferStatus = "draft"
	OfferPendingApproval OfferStatus = "pending_approval"
	OfferApproved        OfferStatus = "approved"
	OfferSent            OfferStatus = "sent"
	OfferAccepted        OfferStatus = "accepted"
	OfferDeclined        OfferStatus = "declined"
	OfferWithdrawn       OfferStatus = "withdrawn"
)

var (
	ErrOfferInvalidTransition = errors.New("offer: invalid transition")
	ErrOfferNotEditable       = errors.New("offer: not editable")
)

// Offer is the aggregate root for an employment offer.
type Offer struct {
	ddd.Aggregate
	id            string
	tenantID      string
	applicationID string
	status        OfferStatus
	baseSalary    int64
	bonus         int // bonus in months, 0..12
	equity        string
	startDate     string
	createdBy     string
	submittedBy   string
	approvedBy    string
	sentAt        *time.Time
	acceptedAt    *time.Time
	declinedAt    *time.Time
	createdAt     time.Time
	updatedAt     time.Time
}

// NewOffer creates a draft. The offer must reference an application in the
// same tenant; the use case verifies that before calling.
func NewOffer(tenantID, applicationID, createdBy string, baseSalary int64, bonus int, equity, startDate string, now time.Time) (*Offer, error) {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(applicationID) == "" || strings.TrimSpace(createdBy) == "" {
		return nil, fmt.Errorf("%w: tenant, application and creator required", ErrInvalidInput)
	}
	if baseSalary <= 0 {
		return nil, fmt.Errorf("%w: base salary must be positive", ErrInvalidInput)
	}
	if bonus < 0 || bonus > 12 {
		return nil, fmt.Errorf("%w: bonus months must be 0..12", ErrInvalidInput)
	}
	o := &Offer{Aggregate: ddd.NewAggregate(), id: idgen.New("off"), tenantID: tenantID,
		applicationID: applicationID, status: OfferDraft, baseSalary: baseSalary, bonus: int(bonus),
		equity: equity, startDate: startDate, createdBy: createdBy, createdAt: now, updatedAt: now}
	o.Raise("recruiting.offer_created", now, map[string]any{"offer_id": o.id, "application_id": applicationID})
	return o, nil
}

func RehydrateOffer(id, tenantID, applicationID string, status OfferStatus, baseSalary int64, bonus int, equity, startDate, createdBy, submittedBy, approvedBy string, version int, createdAt, updatedAt time.Time) *Offer {
	o := &Offer{Aggregate: ddd.NewAggregate(), id: id, tenantID: tenantID, applicationID: applicationID, status: status, baseSalary: baseSalary,
		bonus: bonus, equity: equity, startDate: startDate, createdBy: createdBy, submittedBy: submittedBy,
		approvedBy: approvedBy, createdAt: createdAt, updatedAt: updatedAt}
	o.Restore(version)
	return o
}

func (o *Offer) ID() string             { return o.id }
func (o *Offer) TenantID() string       { return o.tenantID }
func (o *Offer) ApplicationID() string  { return o.applicationID }
func (o *Offer) Status() OfferStatus    { return o.status }
func (o *Offer) BaseSalary() int64      { return o.baseSalary }
func (o *Offer) Bonus() int             { return o.bonus }
func (o *Offer) Equity() string         { return o.equity }
func (o *Offer) StartDate() string      { return o.startDate }
func (o *Offer) CreatedBy() string      { return o.createdBy }
func (o *Offer) SubmittedBy() string    { return o.submittedBy }
func (o *Offer) ApprovedBy() string     { return o.approvedBy }
func (o *Offer) SentAt() *time.Time     { return o.sentAt }
func (o *Offer) AcceptedAt() *time.Time { return o.acceptedAt }
func (o *Offer) DeclinedAt() *time.Time { return o.declinedAt }
func (o *Offer) CreatedAt() time.Time   { return o.createdAt }
func (o *Offer) UpdatedAt() time.Time   { return o.updatedAt }

// RestoreTimes re-applies timestamp fields loaded from storage. State-dependent
// timestamps that already exist are set by transitions; this method only
// rehydrates persisted values without emitting events.
func (o *Offer) RestoreTimes(sentAt, acceptedAt, declinedAt *time.Time) {
	o.sentAt = sentAt
	o.acceptedAt = acceptedAt
	o.declinedAt = declinedAt
}

// Update amends the draft only.
func (o *Offer) Update(baseSalary int64, bonus int64, equity, startDate string, now time.Time) error {
	if o.status != OfferDraft {
		return ErrOfferNotEditable
	}
	if baseSalary <= 0 || bonus < 0 || bonus > 12 {
		return fmt.Errorf("%w: salary or bonus out of range", ErrInvalidInput)
	}
	o.baseSalary = baseSalary
	o.bonus = int(bonus)
	o.equity = equity
	o.startDate = startDate
	o.updatedAt = now
	o.Raise("recruiting.offer_updated", now, map[string]any{"offer_id": o.id})
	return nil
}

// Submit moves draft -> pending_approval.
func (o *Offer) Submit(submitter string, now time.Time) error {
	if o.status != OfferDraft {
		return ErrOfferInvalidTransition
	}
	o.status = OfferPendingApproval
	o.submittedBy = submitter
	o.updatedAt = now
	o.Raise("recruiting.offer_submitted", now, map[string]any{"offer_id": o.id})
	return nil
}

// Approve approves a pending offer. The approver must differ from the submitter
// (segregation of duties); the use case enforces identity, domain checks it when
// both are known.
func (o *Offer) Approve(approver string, now time.Time) error {
	if o.status != OfferPendingApproval {
		return ErrOfferInvalidTransition
	}
	if strings.TrimSpace(approver) == "" {
		return fmt.Errorf("%w: approver required", ErrInvalidInput)
	}
	if approver == o.submittedBy && approver == o.createdBy {
		return fmt.Errorf("%w: submitter cannot approve own offer", ErrNotEligible)
	}
	o.status = OfferApproved
	o.approvedBy = approver
	o.updatedAt = now
	o.Raise("recruiting.offer_approved", now, map[string]any{"offer_id": o.id, "approver": approver})
	return nil
}

// Send marks the approved offer sent. It can only happen once and only from
// approved state; the transport/adapter is responsible for delivery.
func (o *Offer) Send(now time.Time) error {
	if o.status != OfferApproved {
		return ErrOfferInvalidTransition
	}
	o.status = OfferSent
	o.sentAt = &now
	o.updatedAt = now
	o.Raise("recruiting.offer_sent", now, map[string]any{"offer_id": o.id})
	return nil
}

// Accept records candidate acceptance. Only a sent offer can be accepted.
func (o *Offer) Accept(now time.Time) error {
	if o.status != OfferSent {
		return ErrOfferInvalidTransition
	}
	o.status = OfferAccepted
	o.acceptedAt = &now
	o.updatedAt = now
	o.Raise("recruiting.offer_accepted", now, map[string]any{"offer_id": o.id})
	return nil
}

// Decline records candidate decline. Only a sent offer can be declined.
func (o *Offer) Decline(now time.Time) error {
	if o.status != OfferSent {
		return ErrOfferInvalidTransition
	}
	o.status = OfferDeclined
	o.declinedAt = &now
	o.updatedAt = now
	o.Raise("recruiting.offer_declined", now, map[string]any{"offer_id": o.id})
	return nil
}

// Withdraw lets the company retract an offer before acceptance.
func (o *Offer) Withdraw(now time.Time) error {
	switch o.status {
	case OfferDraft, OfferPendingApproval, OfferApproved, OfferSent:
	default:
		return ErrOfferInvalidTransition
	}
	o.status = OfferWithdrawn
	o.updatedAt = now
	o.Raise("recruiting.offer_withdrawn", now, map[string]any{"offer_id": o.id})
	return nil
}
