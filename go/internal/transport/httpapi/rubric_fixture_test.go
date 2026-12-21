package httpapi

import (
	"net/http"
	"testing"
)

// createTestRubric creates the standard two-competency rubric through the HTTP
// API and returns its id. Tests that create scorecards must use a real rubric;
// a scorecard can only reference an existing immutable rubric version.
func createTestRubric(t *testing.T, h *harness, token string) string {
	t.Helper()
	anchors := map[string]string{"1": "poor", "2": "weak", "3": "ok", "4": "good", "5": "excellent"}
	w, data := h.call(http.MethodPost, "/api/rubrics", token, map[string]any{
		"name":        "Standard rubric",
		"description": "test rubric",
		"competencies": []map[string]any{
			{"id": "c1", "name": "Problem solving", "anchors": anchors},
			{"id": "c2", "name": "Collaboration", "anchors": anchors},
		},
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create rubric: %d %s", w.Code, w.Body.String())
	}
	id, _ := data["id"].(string)
	if id == "" {
		t.Fatalf("rubric id missing: %v", data)
	}
	return id
}
