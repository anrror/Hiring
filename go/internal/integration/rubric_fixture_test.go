package integration

import (
	"context"
	"testing"

	evidenceapp "github.com/anrror/Hiring/go/internal/evidence/application"
	interviewapp "github.com/anrror/Hiring/go/internal/interview/application"
)

// standardRubricRequest returns a valid rubric with two competencies c1/c2 used
// by the tests as a real rubric document (c1/c2 ids are referenced by tests).
func standardRubricRequest() interviewapp.CreateRubricRequest {
	return interviewapp.CreateRubricRequest{
		Name: "Standard rubric", Description: "test rubric",
		Competencies: []interviewapp.CompetencyInput{
			{ID: "c1", Name: "Problem solving", Anchors: anchors()},
			{ID: "c2", Name: "Collaboration", Anchors: anchors()},
		},
	}
}

func anchors() map[int]string {
	return map[int]string{1: "poor", 2: "weak", 3: "ok", 4: "good", 5: "excellent"}
}

// seedStandardRubric creates the standard rubric for a tenant using an admin
// context and returns its id. Tests that create evidence drafts must first seed
// a rubric, because a scorecard can only reference an existing rubric version.
func seedStandardRubric(t *testing.T, sys *System, tenantID string) string {
	t.Helper()
	adm := adminCtx("rubric-admin", tenantID)
	v, err := sys.Interview.CreateRubric(adm, standardRubricRequest())
	if err != nil {
		t.Fatalf("seed rubric: %v", err)
	}
	return v.ID
}

// seedStandardRubricForRecruiter is the recruiter-role variant (recruiters may
// also define rubrics).
func seedStandardRubricForRecruiter(t *testing.T, sys *System, tenantID string) string {
	t.Helper()
	rec := recCtx("rubric-rec", tenantID)
	v, err := sys.Interview.CreateRubric(rec, standardRubricRequest())
	if err != nil {
		t.Fatalf("seed rubric: %v", err)
	}
	return v.ID
}

// Aliases keep rubric test helpers readable.
type (
	interviewappAddRubricVersionRequest = interviewapp.AddRubricVersionRequest
	interviewappCompetencyInput         = interviewapp.CompetencyInput
)

var _ = evidenceapp.CreateDraftRequest{}
var _ = context.Background
