package domain

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestNewMemoryValidation(t *testing.T) {
	now := time.Unix(1000, 0)
	if _, err := NewMemory("tnt_a", KindNote, "T", "C", "u1", now); err != nil {
		t.Fatalf("valid memory rejected: %v", err)
	}
	if _, err := NewMemory("", KindNote, "T", "C", "u1", now); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty tenant err = %v", err)
	}
	if _, err := NewMemory("tnt_a", Kind("unknown"), "T", "C", "u1", now); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("unknown kind err = %v", err)
	}
	if _, err := NewMemory("tnt_a", KindNote, "  ", "C", "u1", now); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("blank title err = %v", err)
	}
	if _, err := NewMemory("tnt_a", KindNote, "T", "", "u1", now); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("blank content err = %v", err)
	}
	if _, err := NewMemory("tnt_a", KindNote, strings.Repeat("x", 161), "C", "u1", now); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("long title err = %v", err)
	}
	if _, err := NewMemory("tnt_a", KindNote, "T", strings.Repeat("x", 4001), "u1", now); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("long content err = %v", err)
	}
	// Limits count runes, not bytes: a 160-rune Chinese title is accepted.
	title := strings.Repeat("面", 160)
	if _, err := NewMemory("tnt_a", KindNote, title, "内容", "u1", now); err != nil {
		t.Fatalf("160-rune title rejected: %v", err)
	}
}

func TestMemoryLifecycle(t *testing.T) {
	now := time.Unix(1000, 0)
	m, err := NewMemory("tnt_a", KindEvidenceRule, " 证据规则 ", " 没有原话证据不得给分。 ", "u1", now)
	if err != nil {
		t.Fatal(err)
	}
	if m.Title() != "证据规则" || m.Content() != "没有原话证据不得给分。" {
		t.Fatalf("text not trimmed: %q / %q", m.Title(), m.Content())
	}
	if !m.Active() || m.SourceType() != "manual" {
		t.Fatalf("initial state active=%v source=%q", m.Active(), m.SourceType())
	}
	if len(m.Events()) != 1 || m.Events()[0].Name != "hiring_memory.created" {
		t.Fatalf("create events = %v", m.Events())
	}
	m.ClearEvents()

	// Update only active: title/content stay untouched.
	inactive := false
	if err := m.Update(nil, nil, &inactive, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if m.Active() || m.Title() != "证据规则" {
		t.Fatalf("deactivate changed fields: active=%v title=%q", m.Active(), m.Title())
	}
	if evs := m.Events(); len(evs) != 1 || evs[0].Name != "hiring_memory.updated" || evs[0].Payload.(map[string]any)["active"] != false {
		t.Fatalf("update events = %v", evs)
	}
	m.ClearEvents()
	// A no-op update emits no event and does not change updated_at.
	updatedAt := m.UpdatedAt()
	if err := m.Update(nil, nil, &inactive, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if len(m.Events()) != 0 || !m.UpdatedAt().Equal(updatedAt) {
		t.Fatalf("no-op update emitted %v or changed updated_at", m.Events())
	}
	// Reject an update that would blank the title.
	empty := "   "
	if err := m.Update(&empty, nil, nil, now); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("blank title update err = %v", err)
	}
	// Editing fields while reactivating is a single change/event.
	title := "新标题"
	active := true
	if err := m.Update(&title, nil, &active, now.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if m.Title() != "新标题" || !m.Active() || len(m.Events()) != 1 {
		t.Fatalf("update result title=%q active=%v events=%d", m.Title(), m.Active(), len(m.Events()))
	}
}

func TestRehydrate(t *testing.T) {
	now := time.Unix(1000, 0)
	m, _ := NewMemory("tnt_a", KindNote, "T", "C", "u1", now)
	restored := Rehydrate("mem_1", "tnt_a", KindDecisionPattern, "X", "Y", "manual", "src", false, "u2", 3, now, now.Add(time.Hour))
	if restored.Version() != 3 || restored.BaseVersion() != 3 {
		t.Fatalf("version=%d base=%d", restored.Version(), restored.BaseVersion())
	}
	if restored.ID() != "mem_1" || restored.Active() || restored.CreatedBy() != "u2" {
		t.Fatalf("restored fields: %+v", restored)
	}
	if len(restored.Events()) != 0 {
		t.Fatalf("rehydrate emitted events: %v", restored.Events())
	}
	if len(m.Events()) != 1 {
		t.Fatalf("new memory event count = %d", len(m.Events()))
	}
}
