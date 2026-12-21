package integration

import (
	"context"
	"strings"
	"unicode/utf8"

	interviewapp "github.com/anrror/Hiring/go/internal/interview/application"
	notificationapp "github.com/anrror/Hiring/go/internal/notifications/application"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
)

// InterviewInviteResult is the composed outcome of an interview invitation:
// the created session, the candidate consent link (raw token shown once) and
// the notification queued in the local outbox.
type InterviewInviteResult struct {
	SessionID     string                `json:"session_id"`
	CandidateLink string                `json:"candidate_link"`
	Notification  *notificationapp.View `json:"notification"`
}

// InviteApplication is the cross-context interview-invite orchestration: it
// reads the application, job and candidate (Recruiting), creates an interview
// session and its candidate consent link (Interview), then queues an
// interview_consent_link notification in the local outbox (Notifications).
//
// This is a use-case orchestration over application services, not a shared
// repository access: each step keeps its own context's rules and emits its own
// events. When the caller runs inside a tenant UnitOfWork (durable mode), the
// session, token and notification commit or roll back together.
//
// baseURL is the externally reachable origin configured on the server; the raw
// consent token is only placed in the returned candidate link and the
// notification body, never stored in plaintext.
func (s *System) InviteApplication(ctx context.Context, applicationID, baseURL string) (*InterviewInviteResult, error) {
	p, _, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	if p.Machine {
		return nil, apperr.Forbidden("this action requires a human user")
	}
	if strings.TrimSpace(baseURL) == "" {
		return nil, apperr.Unavailable("PUBLIC_BASE_URL_NOT_CONFIGURED", "PUBLIC_BASE_URL is required to issue a candidate consent link")
	}
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if s.Notifications == nil {
		return nil, apperr.Unavailable("NOTIFICATIONS_NOT_CONFIGURED", "notification outbox is not configured")
	}
	info, err := s.Recruiting.InterviewInviteContext(ctx, applicationID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(info.RubricID) == "" {
		return nil, apperr.New("RUBRIC_REQUIRED", "bind a scoring rubric to the job before inviting the candidate", 400)
	}
	title := info.CandidateName + " · " + info.JobTitle
	if utf8.RuneCountInString(title) > 200 {
		title = string([]rune(title)[:200])
	}
	sess, err := s.Interview.CreateSession(ctx, interviewapp.CreateSessionRequest{
		JobID: info.JobID, Title: title, CandidateID: info.CandidateID, InterviewerID: p.UserID, RubricID: info.RubricID,
	})
	if err != nil {
		return nil, err
	}
	link, err := s.Interview.IssueConsentLink(ctx, sess.ID)
	if err != nil {
		return nil, err
	}
	candidateLink := base + "/consent/" + link.Token
	notification, err := s.Notifications.QueueInterviewInvite(ctx, notificationapp.InterviewInviteMessage{
		ToEmail: info.CandidateEmail, JobTitle: info.JobTitle, SessionID: sess.ID, CandidateLink: candidateLink,
	})
	if err != nil {
		return nil, err
	}
	return &InterviewInviteResult{SessionID: sess.ID, CandidateLink: candidateLink, Notification: notification}, nil
}
