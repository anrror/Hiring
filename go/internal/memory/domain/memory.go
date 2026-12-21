// Package domain is the Hiring Memory bounded context: tenant-private, human
// curated hiring knowledge (rubric standards, interview principles, decision
// patterns, evidence rules, notes). Memory is written by recruiters/admins,
// never learned from candidates, never shared across tenants, and it is only
// context for AI drafts: it never decides a hiring outcome.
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
	ErrInvalidInput      = errors.New("memory: invalid input")
	ErrInvalidTransition = errors.New("memory: invalid transition")
	ErrNotFound          = errors.New("memory: not found")
	ErrVersionConflict   = errors.New("memory: version conflict")
)

// Kind classifies a memory entry. Unknown kinds are rejected rather than being
// silently coerced, so a caller bug is visible; "note" is the explicit generic
// kind.
type Kind string

const (
	KindRubricStandard     Kind = "rubric_standard"
	KindInterviewPrinciple Kind = "interview_principle"
	KindDecisionPattern    Kind = "decision_pattern"
	KindEvidenceRule       Kind = "evidence_rule"
	KindNote               Kind = "note"
)

func (k Kind) Valid() bool {
	switch k {
	case KindRubricStandard, KindInterviewPrinciple, KindDecisionPattern, KindEvidenceRule, KindNote:
		return true
	}
	return false
}

const (
	maxTitleRunes   = 160
	maxContentRunes = 4000
)

// Memory is the aggregate root of one tenant-private hiring memory entry.
type Memory struct {
	ddd.Aggregate
	id         string
	tenantID   string
	kind       Kind
	title      string
	content    string
	sourceType string
	sourceID   string
	active     bool
	createdBy  string
	createdAt  time.Time
	updatedAt  time.Time
}

// NewMemory creates an active memory entry. Source is "manual" (human curated);
// the record is tenant-private.
func NewMemory(tenantID string, kind Kind, title, content, createdBy string, now time.Time) (*Memory, error) {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(createdBy) == "" {
		return nil, fmt.Errorf("%w: tenant and creator required", ErrInvalidInput)
	}
	if !kind.Valid() {
		return nil, fmt.Errorf("%w: unknown memory kind %q", ErrInvalidInput, kind)
	}
	title, content, err := normalizeText(title, content)
	if err != nil {
		return nil, err
	}
	m := &Memory{Aggregate: ddd.NewAggregate(), id: idgen.New("mem"), tenantID: tenantID, kind: kind,
		title: title, content: content, sourceType: "manual", active: true, createdBy: createdBy,
		createdAt: now, updatedAt: now}
	m.Raise("hiring_memory.created", now, map[string]any{"memory_id": m.id, "kind": string(kind), "active": true})
	return m, nil
}

// Rehydrate restores a persisted entry without emitting domain events.
func Rehydrate(id, tenantID string, kind Kind, title, content, sourceType, sourceID string, active bool, createdBy string, version int, createdAt, updatedAt time.Time) *Memory {
	m := &Memory{Aggregate: ddd.NewAggregate(), id: id, tenantID: tenantID, kind: kind, title: title, content: content,
		sourceType: sourceType, sourceID: sourceID, active: active, createdBy: createdBy,
		createdAt: createdAt, updatedAt: updatedAt}
	m.Restore(version)
	return m
}

func (m *Memory) ID() string           { return m.id }
func (m *Memory) TenantID() string     { return m.tenantID }
func (m *Memory) Kind() Kind           { return m.kind }
func (m *Memory) Title() string        { return m.title }
func (m *Memory) Content() string      { return m.content }
func (m *Memory) SourceType() string   { return m.sourceType }
func (m *Memory) SourceID() string     { return m.sourceID }
func (m *Memory) Active() bool         { return m.active }
func (m *Memory) CreatedBy() string    { return m.createdBy }
func (m *Memory) CreatedAt() time.Time { return m.createdAt }
func (m *Memory) UpdatedAt() time.Time { return m.updatedAt }

// Update edits title/content and (de)activates the entry. Only the fields
// supplied are changed; an entry may be deactivated without touching its text.
// Every real change raises one hiring_memory.updated event carrying the new
// active flag, matching the Node audit action.
func (m *Memory) Update(title, content *string, active *bool, now time.Time) error {
	newTitle, newContent := m.title, m.content
	if title != nil {
		newTitle = *title
	}
	if content != nil {
		newContent = *content
	}
	normalizedTitle, normalizedContent, err := normalizeText(newTitle, newContent)
	if err != nil {
		return err
	}
	newActive := m.active
	if active != nil {
		newActive = *active
	}
	if normalizedTitle == m.title && normalizedContent == m.content && newActive == m.active {
		return nil
	}
	m.title = normalizedTitle
	m.content = normalizedContent
	m.active = newActive
	m.updatedAt = now
	m.Raise("hiring_memory.updated", now, map[string]any{"memory_id": m.id, "active": newActive})
	return nil
}

func normalizeText(title, content string) (string, string, error) {
	title = strings.TrimSpace(title)
	content = strings.TrimSpace(content)
	if title == "" || content == "" {
		return "", "", fmt.Errorf("%w: title and content are required", ErrInvalidInput)
	}
	if utf8.RuneCountInString(title) > maxTitleRunes {
		return "", "", fmt.Errorf("%w: title exceeds %d characters", ErrInvalidInput, maxTitleRunes)
	}
	if utf8.RuneCountInString(content) > maxContentRunes {
		return "", "", fmt.Errorf("%w: content exceeds %d characters", ErrInvalidInput, maxContentRunes)
	}
	return title, content, nil
}
