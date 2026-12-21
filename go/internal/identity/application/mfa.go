package application

import (
	"context"
	"strings"

	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
)

// Multi-factor authentication (TOTP).
//
// The two-step login is the Node product's contract: a user with MFA enabled
// must supply a 6-digit code with their password; a missing code is 401
// MFA_REQUIRED and a wrong code is 401 MFA_INVALID. Enrollment is a two-step
// flow (begin returns the secret once, confirm verifies a code before the
// secret becomes active), so a user cannot lock themselves out with a secret
// they never scanned.

// MFAStatusView reports whether MFA is enabled for the caller.
type MFAStatusView struct {
	Enabled bool `json:"enabled"`
}

// MFABeginView is returned once at enrollment start. The secret and otpauth URL
// are shown only here; the secret is stored on the user and never returned by
// any other endpoint.
type MFABeginView struct {
	Secret     string `json:"secret"`
	OtpauthURL string `json:"otpauth_url"`
}

// MFAStatus returns whether the caller's account has MFA enabled.
func (s *Service) MFAStatus(ctx context.Context) (*MFAStatusView, error) {
	p, err := auth.From(ctx)
	if err != nil {
		return nil, apperr.Unauthenticated("authentication required")
	}
	if p.Machine {
		return nil, apperr.Forbidden("api keys cannot read MFA status")
	}
	u, err := s.repos.FindUserByID(ctx, p.UserID)
	if err != nil || u == nil {
		return nil, apperr.NotFound("user not found")
	}
	return &MFAStatusView{Enabled: u.MFAEnabled()}, nil
}

// BeginMFAEnrollment generates a fresh TOTP secret, stores it on the user
// (inactive until confirmed) and returns the secret plus the otpauth URL. The
// raw secret is returned exactly once.
func (s *Service) BeginMFAEnrollment(ctx context.Context) (*MFABeginView, error) {
	p, err := auth.From(ctx)
	if err != nil {
		return nil, apperr.Unauthenticated("authentication required")
	}
	if p.Machine {
		return nil, apperr.Forbidden("api keys cannot manage MFA")
	}
	u, err := s.repos.FindUserByID(ctx, p.UserID)
	if err != nil || u == nil {
		return nil, apperr.NotFound("user not found")
	}
	secret, err := newTOTPSecret()
	if err != nil {
		return nil, apperr.Internal(err)
	}
	// Store the pending secret without enabling MFA. Enrollment completes only
	// after the user confirms a code (ConfirmMFAEnrollment).
	if err := u.SetPendingMFASecret(secret); err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	if err := s.repos.SaveUser(ctx, u); err != nil {
		return nil, apperr.Internal(err)
	}
	return &MFABeginView{Secret: secret, OtpauthURL: otpauthURL("InterviewOS", u.Email(), secret)}, nil
}

// ConfirmMFAEnrollment verifies a code against the pending secret and enables
// MFA. Without a pending secret the request is 400; a wrong code is 400.
func (s *Service) ConfirmMFAEnrollment(ctx context.Context, code string) (*MFAStatusView, error) {
	p, err := auth.From(ctx)
	if err != nil {
		return nil, apperr.Unauthenticated("authentication required")
	}
	if p.Machine {
		return nil, apperr.Forbidden("api keys cannot manage MFA")
	}
	u, err := s.repos.FindUserByID(ctx, p.UserID)
	if err != nil || u == nil {
		return nil, apperr.NotFound("user not found")
	}
	secret := u.MFASecret()
	if secret == "" {
		return nil, apperr.Invalid("MFA enrollment has not been started")
	}
	if !verifyTOTP(secret, code, s.clock.Now()) {
		return nil, apperr.Invalid("invalid MFA code")
	}
	if err := u.EnableMFA(secret, s.clock.Now()); err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	if err := s.repos.SaveUser(ctx, u); err != nil {
		return nil, apperr.Internal(err)
	}
	if err := s.publish(ctx, string(p.TenantID), u.Events()); err != nil {
		return nil, err
	}
	u.ClearEvents()
	return &MFAStatusView{Enabled: true}, nil
}

// DisableMFA removes MFA from the caller's account. A privileged operation; the
// caller must be authenticated with a valid session.
func (s *Service) DisableMFA(ctx context.Context) (*MFAStatusView, error) {
	p, err := auth.From(ctx)
	if err != nil {
		return nil, apperr.Unauthenticated("authentication required")
	}
	if p.Machine {
		return nil, apperr.Forbidden("api keys cannot manage MFA")
	}
	u, err := s.repos.FindUserByID(ctx, p.UserID)
	if err != nil || u == nil {
		return nil, apperr.NotFound("user not found")
	}
	if err := u.DisableMFA(s.clock.Now()); err != nil {
		return nil, apperr.Conflict("MFA is not enabled")
	}
	if err := s.repos.SaveUser(ctx, u); err != nil {
		return nil, apperr.Internal(err)
	}
	if err := s.publish(ctx, string(p.TenantID), u.Events()); err != nil {
		return nil, err
	}
	u.ClearEvents()
	return &MFAStatusView{Enabled: false}, nil
}

// ensure strings import is used in this file's helpers.
var _ = strings.TrimSpace
