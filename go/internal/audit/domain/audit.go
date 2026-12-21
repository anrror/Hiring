// Package domain is the Audit bounded context: immutable, append-only audit
// records. The domain has no update or delete methods by design.
package domain

import (
	"errors"
	"strings"
	"time"

	"github.com/anrror/Hiring/go/internal/platform/idgen"
)

var ErrInvalidInput = errors.New("audit: invalid input")

// ActorType enumerates who caused an audited action.
type ActorType string

const (
	ActorUser      ActorType = "user"
	ActorAI        ActorType = "ai"
	ActorCandidate ActorType = "candidate"
	ActorSystem    ActorType = "system"
	ActorAPIKey    ActorType = "api_key"
	ActorSCIM      ActorType = "scim"
)

// Entry is an immutable audit record. There are intentionally no mutators.
type Entry struct {
	ID         string
	TenantID   string
	ActorType  ActorType
	ActorID    string
	Action     string
	EntityType string
	EntityID   string
	Metadata   map[string]any
	OccurredAt time.Time
	// PrevHash / Hash form a per-tenant tamper-evident chain.
	PrevHash string
	Hash     string
}

// NewEntry validates and constructs an audit entry with a tenant-scoped hash.
// The hash must be computed by the caller or the adapter; the domain validates
// that a chain link is present.
func NewEntry(tenantID string, actorType ActorType, actorID, action, entityType, entityID string, metadata map[string]any, now time.Time) (*Entry, error) {
	if strings.TrimSpace(tenantID) == "" {
		return nil, ErrInvalidInput
	}
	if strings.TrimSpace(action) == "" {
		return nil, ErrInvalidInput
	}
	switch actorType {
	case ActorUser, ActorAI, ActorCandidate, ActorSystem, ActorAPIKey, ActorSCIM:
	default:
		return nil, ErrInvalidInput
	}
	if metadata == nil {
		metadata = map[string]any{}
	}
	return &Entry{ID: idgen.New("aud"), TenantID: tenantID, ActorType: actorType, ActorID: actorID,
		Action: action, EntityType: entityType, EntityID: entityID, Metadata: metadata, OccurredAt: now}, nil
}

// WithHash returns a copy that carries the chain hash.
func (e Entry) WithHash(prevHash, hash string) Entry {
	e.PrevHash = prevHash
	e.Hash = hash
	return e
}

// VerifyChain validates entry ordering and hash links for a contiguous window
// of a tenant's entries. The first entry anchors the window: its PrevHash is
// the hash of the entry immediately before the window (or "" at genesis). The
// hash algorithm itself is adapter-owned; this checks structural continuity.
func VerifyChain(entries []Entry) error {
	if len(entries) == 0 {
		return nil
	}
	prev := entries[0].PrevHash
	for _, e := range entries {
		if e.PrevHash != prev {
			return errors.New("audit: broken hash chain")
		}
		if e.Hash == "" {
			return errors.New("audit: missing hash")
		}
		prev = e.Hash
	}
	return nil
}

// VerifyFullChain validates a chain that starts at genesis (PrevHash == "").
func VerifyFullChain(entries []Entry) error {
	if len(entries) > 0 && entries[0].PrevHash != "" {
		return errors.New("audit: chain does not start at genesis")
	}
	return VerifyChain(entries)
}
