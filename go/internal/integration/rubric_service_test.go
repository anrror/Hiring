package integration

import (
	"errors"
	"testing"
	"time"

	evidenceapp "github.com/anrror/Hiring/go/internal/evidence/application"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/clock"
)

// TestCreateRubricThroughService verifies rubric use cases on the composed
// in-memory system: create, list, get, append version, and that a scorecard is
// pinned to the selected version's competencies only.
func TestCreateRubricThroughService(t *testing.T) {
	sys := NewSystem(clock.Fixed{T: time.Unix(1000, 0)})
	rec := recCtx("u1", "tnt_a")
	rub, err := sys.Interview.CreateRubric(rec, standardRubricRequest())
	if err != nil {
		t.Fatal(err)
	}
	if len(rub.Versions) != 1 || rub.CurrentVersion != 1 {
		t.Fatalf("rubric view = %+v", rub)
	}
	// Append a version with an extra competency; the earlier version stays intact.
	v2, err := sys.Interview.AddRubricVersion(rec, rub.ID, addVersionRequest())
	if err != nil {
		t.Fatalf("add version: %v", err)
	}
	if v2.Version != 2 || len(v2.Competencies) != 3 {
		t.Fatalf("v2 = %+v", v2)
	}
	got, err := sys.Interview.GetRubric(rec, rub.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Versions) != 2 || len(got.Versions[0].Competencies) != 2 {
		t.Fatalf("versions after append = %d (v1 competencies %d)", len(got.Versions), len(got.Versions[0].Competencies))
	}
	rows, err := sys.Interview.ListRubrics(rec, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != rub.ID {
		t.Fatalf("list = %+v", rows)
	}
	// Interviewer cannot define rubrics.
	iv := ContextFor("i1", "tnt_a", "interviewer")
	if _, err := sys.Interview.CreateRubric(iv, standardRubricRequest()); err == nil {
		t.Fatal("interviewer created a rubric")
	}
}

// addVersionRequest appends one competency (c3) to the standard rubric.
func addVersionRequest() interviewappAddRubricVersionRequest {
	return interviewappAddRubricVersionRequest{Competencies: []interviewappCompetencyInput{
		{ID: "c1", Name: "Problem solving", Anchors: anchors()},
		{ID: "c2", Name: "Collaboration", Anchors: anchors()},
		{ID: "c3", Name: "Ownership", Anchors: anchors()},
	}}
}

// TestAIDraftRequiresExistingRubric ensures the scorecard cannot invent
// competencies: unknown rubric, unknown version and foreign competency ids are
// rejected; ids of the pinned version are accepted.
func TestAIDraftRequiresExistingRubric(t *testing.T) {
	sys := NewSystem(clock.Fixed{T: time.Unix(1000, 0)})
	rec := recCtx("u1", "tnt_a")
	rub, err := sys.Interview.CreateRubric(rec, standardRubricRequest())
	if err != nil {
		t.Fatal(err)
	}
	sess, err := sys.Interview.CreateSession(rec, interviewReq("c1", "job_1"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sys.Interview.GrantConsent(rec, sess.ID, []string{"recording", "transcribe", "ai_evaluate"}, "v1"); err != nil {
		t.Fatal(err)
	}
	var ae *apperr.Error
	if _, err := sys.Evidence.CreateDraft(rec, evidenceapp.CreateDraftRequest{
		SessionID: sess.ID, RubricID: "rub_missing", RubricVersion: 1, CompetencyIDs: []string{"c1"},
	}); err == nil || !errors.As(err, &ae) || ae.Code != "NOT_FOUND" {
		t.Fatalf("missing rubric err = %v", err)
	}
	if _, err := sys.Evidence.CreateDraft(rec, evidenceapp.CreateDraftRequest{
		SessionID: sess.ID, RubricID: rub.ID, RubricVersion: 9, CompetencyIDs: []string{"c1"},
	}); err == nil || !errors.As(err, &ae) || ae.Code != "NOT_FOUND" {
		t.Fatalf("missing version err = %v", err)
	}
	if _, err := sys.Evidence.CreateDraft(rec, evidenceapp.CreateDraftRequest{
		SessionID: sess.ID, RubricID: rub.ID, RubricVersion: 1, CompetencyIDs: []string{"c9"},
	}); err == nil || !errors.As(err, &ae) || ae.Code != "VALIDATION" {
		t.Fatalf("foreign competency err = %v", err)
	}
	if _, err := sys.Evidence.CreateDraft(rec, evidenceapp.CreateDraftRequest{
		SessionID: sess.ID, RubricID: rub.ID, RubricVersion: 1, CompetencyIDs: []string{"c1", "c2"},
	}); err != nil {
		t.Fatalf("valid draft: %v", err)
	}
	// Cross-tenant: another tenant cannot see the rubric or draft against it.
	other := recCtx("u2", "tnt_b")
	if _, err := sys.Evidence.CreateDraft(other, evidenceapp.CreateDraftRequest{
		SessionID: sess.ID, RubricID: rub.ID, RubricVersion: 1, CompetencyIDs: []string{"c1"},
	}); err == nil {
		t.Fatal("tenant B created a draft against tenant A's rubric/session")
	}
}
