package integration

import (
	"context"

	evidenceapp "github.com/anrror/Hiring/go/internal/evidence/application"
	interviewapp "github.com/anrror/Hiring/go/internal/interview/application"
)

// sessionAccess adapts the Interview context's per-role session visibility
// rules to the Evidence context's narrow SessionAccess port. Evidence never
// imports Interview; the composition root is the only place that knows both.
type sessionAccess struct {
	interview *interviewapp.Service
}

func newSessionAccess(interview *interviewapp.Service) evidenceapp.SessionAccess {
	return &sessionAccess{interview: interview}
}

func (s *sessionAccess) CanReadSession(ctx context.Context, sessionID string) error {
	return s.interview.CanReadSession(ctx, sessionID)
}

func (s *sessionAccess) CanWriteSession(ctx context.Context, sessionID string) error {
	return s.interview.CanWriteSession(ctx, sessionID)
}

var _ evidenceapp.SessionAccess = (*sessionAccess)(nil)
