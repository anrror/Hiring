package ddd

import (
	"testing"
	"time"
)

func TestAggregateVersionAndEvents(t *testing.T) {
	a := NewAggregate()
	if a.Version() != 1 {
		t.Fatalf("version = %d, want 1", a.Version())
	}
	now := time.Unix(1, 0)
	a.Raise("e1", now, map[string]any{"k": "v"})
	a.RaiseWithMeta("e2", now, nil, map[string]string{"actor": "u1"})
	if a.Version() != 3 {
		t.Fatalf("version = %d, want 3", a.Version())
	}
	evs := a.Events()
	if len(evs) != 2 || evs[0].Name != "e1" || evs[1].Name != "e2" {
		t.Fatalf("events = %+v", evs)
	}
	if evs[1].Metadata["actor"] != "u1" {
		t.Fatalf("metadata lost: %+v", evs[1])
	}
	a.ClearEvents()
	if len(a.Events()) != 0 {
		t.Fatal("clear did not drop events")
	}
	if a.Version() != 3 {
		t.Fatal("clearing events must not reset version")
	}
}

func TestRestoreVersion(t *testing.T) {
	a := NewAggregate()
	a.Restore(7)
	if a.Version() != 7 {
		t.Fatalf("version = %d, want 7", a.Version())
	}
}
