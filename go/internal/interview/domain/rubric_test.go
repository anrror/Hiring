package domain

import (
	"errors"
	"testing"
	"time"
)

func rubricAnchors() map[int]string {
	return map[int]string{1: "poor", 2: "weak", 3: "ok", 4: "good", 5: "excellent"}
}

func TestNewRubricValidatesCompetencies(t *testing.T) {
	now := time.Unix(1000, 0)
	r, err := NewRubric("tnt_a", "Backend", "desc", []Competency{
		{ID: "c1", Name: "Coding", Keywords: []string{"go"}, Anchors: rubricAnchors()},
	}, "u1", now)
	if err != nil {
		t.Fatal(err)
	}
	if r.Name() != "Backend" || len(r.Versions()) != 1 || r.CurrentVersion().Version != 1 {
		t.Fatalf("rubric = %+v", r)
	}
	if r.CreatedAt().IsZero() || r.UpdatedAt().IsZero() {
		t.Fatal("timestamps not set")
	}
	// Missing anchors rejected.
	if _, err := NewRubric("tnt_a", "X", "", []Competency{{ID: "c1", Name: "C"}}, "u1", now); !errors.Is(err, ErrRubricInvalid) {
		t.Fatalf("missing anchors err = %v", err)
	}
	// Duplicate competency rejected.
	dup := []Competency{
		{ID: "c1", Name: "A", Anchors: rubricAnchors()},
		{ID: "c1", Name: "B", Anchors: rubricAnchors()},
	}
	if _, err := NewRubric("tnt_a", "X", "", dup, "u1", now); !errors.Is(err, ErrRubricInvalid) {
		t.Fatalf("duplicate competency err = %v", err)
	}
	// Empty competencies rejected; missing tenant/creator rejected.
	if _, err := NewRubric("tnt_a", "X", "", nil, "u1", now); err == nil {
		t.Fatal("empty competencies accepted")
	}
	if _, err := NewRubric("", "X", "", []Competency{{ID: "c1", Name: "A", Anchors: rubricAnchors()}}, "u1", now); err == nil {
		t.Fatal("missing tenant accepted")
	}
	if _, err := NewRubric("tnt_a", "X", "", []Competency{{ID: "c1", Name: "A", Anchors: rubricAnchors()}}, "", now); err == nil {
		t.Fatal("missing creator accepted")
	}
}

// TestRubricVersionsAreAppendOnly verifies a new version never mutates earlier
// ones and is numbered sequentially.
func TestRubricVersionsAreAppendOnly(t *testing.T) {
	now := time.Unix(1000, 0)
	r, err := NewRubric("tnt_a", "Backend", "", []Competency{
		{ID: "c1", Name: "Coding", Anchors: rubricAnchors()},
	}, "u1", now)
	if err != nil {
		t.Fatal(err)
	}
	firstID := r.CurrentVersion().ID
	v2, err := r.AddVersion([]Competency{
		{ID: "c1", Name: "Coding", Anchors: rubricAnchors()},
		{ID: "c2", Name: "Design", Anchors: rubricAnchors()},
	}, "u2", now)
	if err != nil {
		t.Fatal(err)
	}
	if v2.Version != 2 || v2.CreatedBy != "u2" {
		t.Fatalf("v2 = %+v", v2)
	}
	versions := r.Versions()
	if len(versions) != 2 || versions[0].ID != firstID || len(versions[0].Competencies) != 1 {
		t.Fatalf("earlier version changed: %+v", versions)
	}
	if len(versions[1].Competencies) != 2 {
		t.Fatalf("new version competencies = %d", len(versions[1].Competencies))
	}
	found, ok := r.FindVersion(firstID)
	if !ok || found.Version != 1 {
		t.Fatalf("FindVersion = %+v, %v", found, ok)
	}
	if _, ok := r.FindVersion("rbv_missing"); ok {
		t.Fatal("unknown version found")
	}
}
