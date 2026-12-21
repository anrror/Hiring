package application

import (
	"context"
	"errors"
	"strings"
	"time"

	domain "github.com/anrror/Hiring/go/internal/interview/domain"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/events"
)

// Rubric management use cases.
//
// A rubric is the scoring standard of an interview. Its versions are immutable:
// a new version is appended and old scorecards keep referring to the version
// they were scored with. Creating a draft evaluation reads the competencies of
// the pinned version through CompetencyIDs, so an evaluation can no longer
// carry competency ids that do not belong to a real rubric.

// CompetencyInput is the application-level competency payload. Anchors map a
// score 1..5 to an observable behaviour description.
type CompetencyInput struct {
	ID       string
	Name     string
	Keywords []string
	Anchors  map[int]string
}

// CreateRubricRequest creates a rubric with its first version.
type CreateRubricRequest struct {
	Name         string
	Description  string
	Competencies []CompetencyInput
}

// AddRubricVersionRequest appends a new immutable version to a rubric.
type AddRubricVersionRequest struct {
	Competencies []CompetencyInput
}

// RubricCompetency is the safe presentation of a competency.
type RubricCompetency struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	Keywords []string          `json:"keywords,omitempty"`
	Anchors  map[string]string `json:"anchors"`
}

// RubricVersionView is one immutable rubric version.
type RubricVersionView struct {
	ID           string             `json:"id"`
	Version      int                `json:"version"`
	Competencies []RubricCompetency `json:"competencies"`
	CreatedBy    string             `json:"created_by"`
	CreatedAt    time.Time          `json:"created_at"`
}

// RubricView is the API representation of a rubric with all its versions.
type RubricView struct {
	ID             string              `json:"id"`
	Name           string              `json:"name"`
	Description    string              `json:"description,omitempty"`
	CurrentVersion int                 `json:"current_version"`
	Versions       []RubricVersionView `json:"versions"`
}

func toDomainCompetencies(in []CompetencyInput) []domain.Competency {
	out := make([]domain.Competency, 0, len(in))
	for _, c := range in {
		out = append(out, domain.Competency{ID: c.ID, Name: c.Name, Keywords: append([]string(nil), c.Keywords...), Anchors: cloneAnchors(c.Anchors)})
	}
	return out
}

func cloneAnchors(in map[int]string) map[int]string {
	out := make(map[int]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func toRubricVersionView(v domain.RubricVersion) RubricVersionView {
	comps := make([]RubricCompetency, 0, len(v.Competencies))
	for _, c := range v.Competencies {
		anchors := make(map[string]string, len(c.Anchors))
		for score, text := range c.Anchors {
			anchors = setAnchor(anchors, score, text)
		}
		comps = append(comps, RubricCompetency{ID: c.ID, Name: c.Name, Keywords: append([]string(nil), c.Keywords...), Anchors: anchors})
	}
	return RubricVersionView{ID: v.ID, Version: v.Version, Competencies: comps, CreatedBy: v.CreatedBy, CreatedAt: v.CreatedAt}
}

func setAnchor(anchors map[string]string, score int, text string) map[string]string {
	anchors[anchorKey(score)] = text
	return anchors
}

func anchorKey(score int) string {
	// Anchors are 1..5; avoid importing strconv in this file's hot path by
	// formatting with a small fixed table.
	switch score {
	case 1:
		return "1"
	case 2:
		return "2"
	case 3:
		return "3"
	case 4:
		return "4"
	case 5:
		return "5"
	default:
		return "0"
	}
}

func toRubricView(r *domain.Rubric) *RubricView {
	versions := r.Versions()
	out := &RubricView{ID: r.ID(), Name: r.Name(), Description: r.Description(), CurrentVersion: r.CurrentVersion().Version}
	out.Versions = make([]RubricVersionView, 0, len(versions))
	for _, v := range versions {
		out.Versions = append(out.Versions, toRubricVersionView(v))
	}
	return out
}

func mapRubricErr(err error) error {
	if err == nil {
		return nil
	}
	var ae *apperr.Error
	if errors.As(err, &ae) {
		return ae
	}
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return apperr.NotFound("rubric not found")
	case errors.Is(err, domain.ErrVersionConflict):
		return apperr.Conflict("rubric was modified concurrently; retry")
	case errors.Is(err, domain.ErrRubricInvalid), errors.Is(err, domain.ErrRubricVersionExists):
		return apperr.Invalid(err.Error())
	default:
		return apperr.Internal(err)
	}
}

// CreateRubric creates a rubric with its first version. Admins and recruiters
// may define scoring standards; interviewers and observers may only read them.
func (s *Service) CreateRubric(ctx context.Context, req CreateRubricRequest) (*RubricView, error) {
	p, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	if s.rubrics == nil {
		return nil, apperr.Unavailable("RUBRIC_STORE_NOT_CONFIGURED", "rubric storage is not configured")
	}
	r, err := domain.NewRubric(string(tid), strings.TrimSpace(req.Name), strings.TrimSpace(req.Description), toDomainCompetencies(req.Competencies), p.UserID, s.clock.Now())
	if err != nil {
		return nil, mapRubricErr(err)
	}
	if err := s.rubrics.Save(ctx, string(tid), r); err != nil {
		return nil, mapRubricErr(err)
	}
	if err := s.publishRubric(ctx, r); err != nil {
		return nil, err
	}
	return toRubricView(r), nil
}

// GetRubric returns a rubric with all its immutable versions.
func (s *Service) GetRubric(ctx context.Context, rubricID string) (*RubricView, error) {
	_, tid, err := auth.Guard(ctx)
	if err != nil {
		return nil, err
	}
	if s.rubrics == nil {
		return nil, apperr.Unavailable("RUBRIC_STORE_NOT_CONFIGURED", "rubric storage is not configured")
	}
	r, err := s.rubrics.FindByID(ctx, string(tid), rubricID)
	if err != nil {
		return nil, mapRubricErr(err)
	}
	return toRubricView(r), nil
}

// ListRubrics returns the tenant's rubrics, newest first.
func (s *Service) ListRubrics(ctx context.Context, limit int) ([]RubricView, error) {
	_, tid, err := auth.Guard(ctx)
	if err != nil {
		return nil, err
	}
	if s.rubrics == nil {
		return nil, apperr.Unavailable("RUBRIC_STORE_NOT_CONFIGURED", "rubric storage is not configured")
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	rows, err := s.rubrics.List(ctx, string(tid), limit)
	if err != nil {
		return nil, mapRubricErr(err)
	}
	out := make([]RubricView, 0, len(rows))
	for _, r := range rows {
		out = append(out, *toRubricView(r))
	}
	return out, nil
}

// AddRubricVersion appends an immutable new version. Existing versions are
// never edited, so scorecards pinned to an earlier version stay reproducible.
func (s *Service) AddRubricVersion(ctx context.Context, rubricID string, req AddRubricVersionRequest) (*RubricVersionView, error) {
	p, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	if s.rubrics == nil {
		return nil, apperr.Unavailable("RUBRIC_STORE_NOT_CONFIGURED", "rubric storage is not configured")
	}
	r, err := s.rubrics.FindByID(ctx, string(tid), rubricID)
	if err != nil {
		return nil, mapRubricErr(err)
	}
	v, err := r.AddVersion(toDomainCompetencies(req.Competencies), p.UserID, s.clock.Now())
	if err != nil {
		return nil, mapRubricErr(err)
	}
	if err := s.rubrics.Save(ctx, string(tid), r); err != nil {
		return nil, mapRubricErr(err)
	}
	if err := s.publishRubric(ctx, r); err != nil {
		return nil, err
	}
	view := toRubricVersionView(v)
	return &view, nil
}

// CompetencyIDs returns the competency ids of one immutable rubric version.
// Evidence uses it through its narrow RubricReader port to pin a scorecard to
// the rubric the evaluator selected instead of trusting ids from the request.
func (s *Service) CompetencyIDs(ctx context.Context, rubricID string, version int) ([]string, error) {
	if strings.TrimSpace(rubricID) == "" {
		return nil, apperr.Invalid("rubric_id is required")
	}
	if version < 1 {
		return nil, apperr.Invalid("rubric_version must be >= 1")
	}
	_, tid, err := auth.Guard(ctx)
	if err != nil {
		return nil, err
	}
	if s.rubrics == nil {
		return nil, apperr.Unavailable("RUBRIC_STORE_NOT_CONFIGURED", "rubric storage is not configured")
	}
	r, err := s.rubrics.FindByID(ctx, string(tid), rubricID)
	if err != nil {
		return nil, mapRubricErr(err)
	}
	for _, v := range r.Versions() {
		if v.Version == version {
			out := make([]string, 0, len(v.Competencies))
			for _, c := range v.Competencies {
				out = append(out, c.ID)
			}
			return out, nil
		}
	}
	return nil, apperr.NotFound("rubric version not found")
}

// publishRubric publishes the rubric's pending version events to the bus,
// attributing them to the acting principal.
func (s *Service) publishRubric(ctx context.Context, r *domain.Rubric) error {
	evs := r.Events()
	r.ClearEvents()
	if s.bus == nil {
		return nil
	}
	for _, ev := range evs {
		env := events.Envelope{
			TenantID: r.TenantID(), Name: ev.Name, OccurredAt: ev.OccurredAt,
			Payload: ev.Payload, Metadata: mergeEventMetadata(ctx, ev.Metadata),
		}
		if err := s.bus.Publish(ctx, env); err != nil {
			return apperr.Internal(err)
		}
	}
	return nil
}
