package integration

import (
	"context"
	"strings"

	evidenceapp "github.com/anrror/Hiring/go/internal/evidence/application"
	interviewapp "github.com/anrror/Hiring/go/internal/interview/application"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
)

// sessionConsent adapts the Interview context's consent view to the Evidence
// context's narrow ConsentReader port. It is the only bridge between the two
// contexts; neither imports the other's application package.
type sessionConsent struct {
	interview *interviewapp.Service
}

func newSessionConsent(interview *interviewapp.Service) evidenceapp.ConsentReader {
	return &sessionConsent{interview: interview}
}

// MustAllowAI enforces the candidate's explicit ai_evaluate consent purpose.
// Declined, withdrawn or never-granted consent all fail closed with the same
// 403 so no AI-derived evidence can be produced without a granted purpose.
func (s *sessionConsent) MustAllowAI(ctx context.Context, sessionID string) error {
	view, err := s.interview.ConsentFor(ctx, sessionID)
	if err != nil {
		return err
	}
	if view.State != "granted" {
		return apperr.Forbidden("candidate consent for AI evaluation is not granted")
	}
	for _, sc := range view.Scopes {
		if strings.TrimSpace(sc) == "ai_evaluate" {
			return nil
		}
	}
	return apperr.Forbidden("candidate has not consented to AI evaluation")
}
