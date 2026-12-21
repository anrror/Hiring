package integration

import (
	"context"

	evidenceapp "github.com/anrror/Hiring/go/internal/evidence/application"
	interviewapp "github.com/anrror/Hiring/go/internal/interview/application"
)

// sessionRubric adapts the Interview context's rubric repository to the
// Evidence context's narrow RubricReader port. Evidence never imports Interview;
// the composition root is the only place that knows both.
type sessionRubric struct {
	interview *interviewapp.Service
}

func newSessionRubric(interview *interviewapp.Service) evidenceapp.RubricReader {
	return &sessionRubric{interview: interview}
}

// CompetencyIDs resolves the competency ids of one immutable rubric version in
// the caller's tenant.
func (s *sessionRubric) CompetencyIDs(ctx context.Context, rubricID string, version int) ([]string, error) {
	return s.interview.CompetencyIDs(ctx, rubricID, version)
}

var _ evidenceapp.RubricReader = (*sessionRubric)(nil)
