package domain

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anrror/Hiring/go/internal/platform/ddd"
	"github.com/anrror/Hiring/go/internal/platform/idgen"
)

// Competency is one scored dimension of a rubric.
type Competency struct {
	ID       string
	Name     string
	Keywords []string
	// Anchors maps score 1..5 to an observable behaviour description.
	Anchors map[int]string
}

func (c Competency) validate() error {
	if strings.TrimSpace(c.ID) == "" || strings.TrimSpace(c.Name) == "" {
		return errors.New("rubric: competency id and name are required")
	}
	if len(c.Anchors) != 5 {
		return errors.New("rubric: competency requires anchors 1..5")
	}
	for i := 1; i <= 5; i++ {
		if strings.TrimSpace(c.Anchors[i]) == "" {
			return fmt.Errorf("rubric: competency %s missing anchor %d", c.ID, i)
		}
	}
	return nil
}

// RubricVersion is an immutable version of a rubric. Sessions reference a
// specific version, so editing a rubric never changes historical scores.
type RubricVersion struct {
	ID           string
	Version      int
	Competencies []Competency
	CreatedAt    time.Time
	CreatedBy    string
}

func (v RubricVersion) validate() error {
	if len(v.Competencies) == 0 {
		return errors.New("rubric: at least one competency is required")
	}
	if len(v.Competencies) > 30 {
		return errors.New("rubric: too many competencies (max 30)")
	}
	seen := map[string]bool{}
	totalAnchors := 0
	for _, c := range v.Competencies {
		if err := c.validate(); err != nil {
			return err
		}
		if seen[c.ID] {
			return fmt.Errorf("rubric: duplicate competency %s", c.ID)
		}
		seen[c.ID] = true
		totalAnchors += len(c.Anchors)
	}
	if totalAnchors == 0 {
		return errors.New("rubric: anchors are required")
	}
	return nil
}

// Rubric is the aggregate root. Versions are append-only: a new version creates
// a new RubricVersion, and sessions pin the version id they were started with.
type Rubric struct {
	ddd.Aggregate
	id          string
	tenantID    string
	name        string
	description string
	versions    []RubricVersion
	createdAt   time.Time
	updatedAt   time.Time
}

var (
	ErrRubricVersionExists = errors.New("rubric: version already exists")
	ErrRubricInvalid       = errors.New("rubric: invalid rubric")
)

// NewRubric creates a rubric with its first version.
func NewRubric(tenantID, name, description string, competencies []Competency, createdBy string, now time.Time) (*Rubric, error) {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(createdBy) == "" {
		return nil, errors.New("rubric: tenant and creator are required")
	}
	if strings.TrimSpace(name) == "" || utf8.RuneCountInString(name) > 120 {
		return nil, errors.New("rubric: name is required (max 120 chars)")
	}
	first := RubricVersion{ID: idgen.New("rbv"), Version: 1, Competencies: competencies, CreatedAt: now, CreatedBy: createdBy}
	if err := first.validate(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRubricInvalid, err)
	}
	r := &Rubric{Aggregate: ddd.NewAggregate(), id: idgen.New("rub"), tenantID: tenantID, name: name,
		description: description, versions: []RubricVersion{first}, createdAt: now, updatedAt: now}
	r.Raise("interview.rubric_created", now, map[string]any{"rubric_id": r.id, "version_id": first.ID})
	return r, nil
}

// RehydrateRubric restores a rubric.
func RehydrateRubric(id, tenantID, name, description string, versions []RubricVersion, version int, createdAt, updatedAt time.Time) *Rubric {
	r := &Rubric{id: id, tenantID: tenantID, name: name, description: description, versions: versions,
		createdAt: createdAt, updatedAt: updatedAt}
	r.Restore(version)
	return r
}

func (r *Rubric) ID() string                { return r.id }
func (r *Rubric) TenantID() string          { return r.tenantID }
func (r *Rubric) Name() string              { return r.name }
func (r *Rubric) Description() string       { return r.description }
func (r *Rubric) Versions() []RubricVersion { return append([]RubricVersion(nil), r.versions...) }
func (r *Rubric) CreatedAt() time.Time      { return r.createdAt }
func (r *Rubric) UpdatedAt() time.Time      { return r.updatedAt }

// CurrentVersion returns the newest version.
func (r *Rubric) CurrentVersion() RubricVersion { return r.versions[len(r.versions)-1] }

// FindVersion returns a pinned version by id.
func (r *Rubric) FindVersion(id string) (RubricVersion, bool) {
	for _, v := range r.versions {
		if v.ID == id {
			return v, true
		}
	}
	return RubricVersion{}, false
}

// AddVersion appends an immutable new version. Old versions are never edited.
func (r *Rubric) AddVersion(competencies []Competency, createdBy string, now time.Time) (RubricVersion, error) {
	next := RubricVersion{ID: idgen.New("rbv"), Version: len(r.versions) + 1, Competencies: competencies,
		CreatedAt: now, CreatedBy: createdBy}
	if err := next.validate(); err != nil {
		return RubricVersion{}, fmt.Errorf("%w: %v", ErrRubricInvalid, err)
	}
	r.versions = append(r.versions, next)
	r.updatedAt = now
	r.Raise("interview.rubric_version_added", now, map[string]any{"rubric_id": r.id, "version_id": next.ID, "version": next.Version})
	return next, nil
}
