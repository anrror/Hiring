package domain

import (
	"testing"
	"time"
)

func TestNewEntryValidation(t *testing.T) {
	now := time.Unix(1000, 0)
	if _, err := NewEntry("", ActorUser, "u", "x", "e", "id", nil, now); err == nil {
		t.Fatal("missing tenant must fail")
	}
	if _, err := NewEntry("tnt_a", ActorUser, "u", "", "e", "id", nil, now); err == nil {
		t.Fatal("missing action must fail")
	}
	if _, err := NewEntry("tnt_a", ActorType("alien"), "u", "x", "e", "id", nil, now); err == nil {
		t.Fatal("unknown actor type must fail")
	}
	e, err := NewEntry("tnt_a", ActorAI, "", "agent.run_completed", "agent_run", "run_1", nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if e.Metadata == nil {
		t.Fatal("metadata must be normalized to a map")
	}
}

func TestVerifyChain(t *testing.T) {
	now := time.Unix(1000, 0)
	e1, _ := NewEntry("tnt_a", ActorUser, "u1", "a", "e", "1", nil, now)
	e2, _ := NewEntry("tnt_a", ActorUser, "u1", "b", "e", "2", nil, now)
	h1 := e1.WithHash("", "h1")
	h2 := e2.WithHash("h1", "h2")
	if err := VerifyChain([]Entry{h1, h2}); err != nil {
		t.Fatalf("valid chain rejected: %v", err)
	}
	broken := h2
	broken.PrevHash = "wrong"
	if err := VerifyChain([]Entry{h1, broken}); err == nil {
		t.Fatal("broken chain must fail")
	}
}
