// Package domain is the Agent bounded context: AI agent runs, their steps and
// human approval gates. AI may draft and suggest; it may never change hiring
// outcomes without a human approval recorded on an AgentRun.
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

var (
	ErrInvalidInput      = errors.New("agent: invalid input")
	ErrInvalidTransition = errors.New("agent: invalid transition")
	ErrNotApproved       = errors.New("agent: run not approved")
	ErrAlreadyDecided    = errors.New("agent: run already decided")
)

// AgentKind enumerates the AI agents.
type AgentKind string

const (
	AgentJobIntake AgentKind = "job_intake"
	AgentScreening AgentKind = "screening_agent"
	AgentSourcing  AgentKind = "sourcing_agent"
	AgentReview    AgentKind = "review_agent"
	AgentCopilot   AgentKind = "copilot"
)

func (k AgentKind) Valid() bool {
	switch k {
	case AgentJobIntake, AgentScreening, AgentSourcing, AgentReview, AgentCopilot:
		return true
	}
	return false
}

// RunStatus is the AgentRun lifecycle.
type RunStatus string

const (
	RunRunning   RunStatus = "running"
	RunCompleted RunStatus = "completed"
	RunFailed    RunStatus = "failed"
	RunApproved  RunStatus = "approved"
	RunRejected  RunStatus = "rejected"
)

// Step records one tool/model step. It must not contain raw candidate content;
// store ids/references and counts only.
type Step struct {
	Name      string
	Status    string
	Detail    string
	StartedAt time.Time
	EndedAt   *time.Time
}

// AgentRun is the aggregate root for one AI invocation. It carries the human
// decision gate and the approval record.
type AgentRun struct {
	ddd.Aggregate
	id               string
	tenantID         string
	kind             AgentKind
	status           RunStatus
	inputRef         string // e.g. "session:int_..." or "application:app_..." — never raw content
	outputRef        string
	outputJSON       string
	steps            []Step
	model            string
	provider         string
	needsApproval    bool
	createdBy        string
	approvedBy       string
	rejectedBy       string
	decisionAt       *time.Time
	promptTokens     int
	completionTokens int
	createdAt        time.Time
	updatedAt        time.Time
}

func NewRun(tenantID string, kind AgentKind, inputRef, createdBy string, needsApproval bool, now time.Time) (*AgentRun, error) {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(createdBy) == "" {
		return nil, fmt.Errorf("%w: tenant and creator required", ErrInvalidInput)
	}
	if !kind.Valid() {
		return nil, fmt.Errorf("%w: unknown agent kind", ErrInvalidInput)
	}
	if strings.TrimSpace(inputRef) == "" {
		return nil, fmt.Errorf("%w: input reference required", ErrInvalidInput)
	}
	r := &AgentRun{Aggregate: ddd.NewAggregate(), id: idgen.New("run"), tenantID: tenantID, kind: kind,
		status: RunRunning, inputRef: inputRef, needsApproval: needsApproval, createdBy: createdBy,
		createdAt: now, updatedAt: now}
	r.Raise("agent.run_started", now, map[string]any{"run_id": r.id, "agent": string(kind)})
	return r, nil
}

func Rehydrate(id, tenantID string, kind AgentKind, status RunStatus, inputRef, outputRef, outputJSON string, steps []Step, model, provider string, needsApproval bool, createdBy, approvedBy, rejectedBy string, decisionAt *time.Time, promptTokens, completionTokens, version int, createdAt, updatedAt time.Time) *AgentRun {
	r := &AgentRun{Aggregate: ddd.NewAggregate(), id: id, tenantID: tenantID, kind: kind, status: status, inputRef: inputRef, outputRef: outputRef,
		outputJSON: outputJSON, steps: steps, model: model, provider: provider, needsApproval: needsApproval,
		createdBy: createdBy, approvedBy: approvedBy, rejectedBy: rejectedBy, decisionAt: decisionAt,
		promptTokens: promptTokens, completionTokens: completionTokens, createdAt: createdAt, updatedAt: updatedAt}
	r.Restore(version)
	return r
}

func (r *AgentRun) ID() string             { return r.id }
func (r *AgentRun) TenantID() string       { return r.tenantID }
func (r *AgentRun) Kind() AgentKind        { return r.kind }
func (r *AgentRun) Status() RunStatus      { return r.status }
func (r *AgentRun) NeedsApproval() bool    { return r.needsApproval }
func (r *AgentRun) InputRef() string       { return r.inputRef }
func (r *AgentRun) OutputRef() string      { return r.outputRef }
func (r *AgentRun) OutputJSON() string     { return r.outputJSON }
func (r *AgentRun) Model() string          { return r.model }
func (r *AgentRun) Provider() string       { return r.provider }
func (r *AgentRun) CreatedBy() string      { return r.createdBy }
func (r *AgentRun) ApprovedBy() string     { return r.approvedBy }
func (r *AgentRun) RejectedBy() string     { return r.rejectedBy }
func (r *AgentRun) DecisionAt() *time.Time { return r.decisionAt }
func (r *AgentRun) PromptTokens() int      { return r.promptTokens }
func (r *AgentRun) CompletionTokens() int  { return r.completionTokens }
func (r *AgentRun) Steps() []Step          { return append([]Step(nil), r.steps...) }
func (r *AgentRun) CreatedAt() time.Time   { return r.createdAt }
func (r *AgentRun) UpdatedAt() time.Time   { return r.updatedAt }

// AddStep appends a step while the run is running.
func (r *AgentRun) AddStep(step Step) error {
	if r.status != RunRunning {
		return ErrInvalidTransition
	}
	if strings.TrimSpace(step.Name) == "" {
		return fmt.Errorf("%w: step name required", ErrInvalidInput)
	}
	r.steps = append(r.steps, step)
	r.updatedAt = time.Now().UTC()
	return nil
}

// Complete records model output and usage. If the run needs approval it stays
// completed (awaiting a human), never approved automatically.
func (r *AgentRun) Complete(provider, model, outputRef, outputJSON string, promptTokens, completionTokens int, now time.Time) error {
	if r.status != RunRunning {
		return ErrInvalidTransition
	}
	r.status = RunCompleted
	r.provider = provider
	r.model = model
	r.outputRef = outputRef
	if utf8.RuneCountInString(outputJSON) > 200000 {
		return fmt.Errorf("%w: output too large", ErrInvalidInput)
	}
	r.outputJSON = outputJSON
	r.promptTokens = promptTokens
	r.completionTokens = completionTokens
	r.updatedAt = now
	r.Raise("agent.run_completed", now, map[string]any{"run_id": r.id, "agent": string(r.kind)})
	return nil
}

// Fail marks a run failed; failure is recoverable by starting a new run.
func (r *AgentRun) Fail(reason string, now time.Time) error {
	if r.status != RunRunning {
		return ErrInvalidTransition
	}
	r.status = RunFailed
	r.updatedAt = now
	r.Raise("agent.run_failed", now, map[string]any{"run_id": r.id, "reason": reason})
	return nil
}

// Approve records a human approval. Only a completed run awaiting approval can
// be approved; the approver must not be the same actor who triggered it.
func (r *AgentRun) Approve(approver string, now time.Time) error {
	if r.status != RunCompleted {
		return ErrInvalidTransition
	}
	if !r.needsApproval {
		return fmt.Errorf("%w: run does not require approval", ErrInvalidTransition)
	}
	if strings.TrimSpace(approver) == "" {
		return fmt.Errorf("%w: approver required", ErrInvalidInput)
	}
	if approver == r.createdBy {
		return fmt.Errorf("%w: approver must differ from requester", ErrInvalidTransition)
	}
	r.status = RunApproved
	r.approvedBy = approver
	r.decisionAt = &now
	r.updatedAt = now
	r.Raise("agent.run_approved", now, map[string]any{"run_id": r.id, "approver": approver})
	return nil
}

// Reject records a human rejection.
func (r *AgentRun) Reject(reviewer string, now time.Time) error {
	if r.status != RunCompleted {
		return ErrInvalidTransition
	}
	if strings.TrimSpace(reviewer) == "" {
		return fmt.Errorf("%w: reviewer required", ErrInvalidInput)
	}
	r.status = RunRejected
	r.rejectedBy = reviewer
	r.decisionAt = &now
	r.updatedAt = now
	r.Raise("agent.run_rejected", now, map[string]any{"run_id": r.id, "reviewer": reviewer})
	return nil
}
