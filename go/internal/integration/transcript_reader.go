package integration

import (
	"context"
	"strings"

	evidenceapp "github.com/anrror/Hiring/go/internal/evidence/application"
	interviewapp "github.com/anrror/Hiring/go/internal/interview/application"
)

// sessionTranscript adapts the Interview context's stored transcript to the
// Evidence context's narrow TranscriptReader port. Evidence never imports
// Interview; the composition root is the only place that knows both.
//
// The reader only ever returns the LATEST transcript. An earlier version is
// history; quotes are verified against the version the reviewer is working
// from.
type sessionTranscript struct {
	interview *interviewapp.Service
}

func newSessionTranscript(interview *interviewapp.Service) evidenceapp.TranscriptReader {
	return &sessionTranscript{interview: interview}
}

// TranscriptText returns the latest stored transcript's text and version for a
// session. A session with no transcript yields a NotFound error, so an AI draft
// cannot be attached without recorded evidence.
func (s *sessionTranscript) TranscriptText(ctx context.Context, sessionID string) (string, int, error) {
	view, err := s.interview.LatestTranscript(ctx, sessionID)
	if err != nil {
		return "", 0, err
	}
	if strings.TrimSpace(view.Text) == "" {
		return "", view.Version, nil
	}
	return view.Text, view.Version, nil
}

var _ evidenceapp.TranscriptReader = (*sessionTranscript)(nil)
