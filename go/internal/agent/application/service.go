// Package application holds Agent use cases. AI may create runs and drafts;
// only a different human can approve a run that requires approval; never does a
// run mutate hiring outcomes directly.
package application

import (
	"context"
	"errors"
	"strings"
	"time"

	domain "github.com/anrror/Hiring/go/internal/agent/domain"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/events"
)

// QuotaGuard enforces the tenant's AI quota before an AI operation starts. The
// composition root adapts the Billing context to this port so Agent does not
// import Billing.
type QuotaGuard interface {
	CheckAIQuota(ctx context.Context, tenantID string) error
}

// UsageRecorder meters model token consumption. It is an at-least-once sink:
// the idempotency key makes retries safe.
type UsageRecorder interface {
	RecordLLMTokens(ctx context.Context, tenantID, refID, idemKey string, tokens int) error
}

// ModelMessage is one prompt message passed to the model gateway.
type ModelMessage struct {
	Role    string
	Content string
}

// ModelRequest is one model invocation for an agent run.
type ModelRequest struct {
	TenantID string
	Kind     domain.AgentKind
	Messages []ModelMessage
	JSONMode bool
}

// ModelResult is the model's reply and reported usage.
type ModelResult struct {
	Provider         string
	Model            string
	Content          string
	PromptTokens     int
	CompletionTokens int
}

// ModelInvoker is the port for calling a language model. The gateway adapter
// owns the provider protocol; this package never imports a provider SDK. The
// port is optional: without it, runs are driven externally via CompleteRun.
type ModelInvoker interface {
	Invoke(ctx context.Context, req ModelRequest) (ModelResult, error)
}

// MemoryEntry is one tenant-private hiring memory item used as prompt context.
// It is human-curated knowledge, never candidate data and never a decision.
type MemoryEntry struct {
	Kind    string
	Title   string
	Content string
}

// MemoryProvider supplies the tenant's active hiring memory for prompt context.
// The composition root adapts the Memory context to this port so Agent does not
// import Memory. A provider failure aborts the run before any model call, which
// is safer than silently running without the tenant's guardrails.
type MemoryProvider interface {
	ActiveMemory(ctx context.Context, tenantID string, limit int) ([]MemoryEntry, error)
}

// ErrModelUnavailable is returned when an execute request arrives but no model
// gateway is configured. It is never replaced by a fabricated response.
var ErrModelUnavailable = errors.New("model gateway is not configured")

type Service struct {
	repo   domain.RunRepository
	bus    events.Bus
	clock  clock.Clock
	quota  QuotaGuard
	usage  UsageRecorder
	model  ModelInvoker
	memory MemoryProvider
}

func NewService(repo domain.RunRepository, bus events.Bus, clk clock.Clock) *Service {
	if clk == nil {
		clk = clock.System{}
	}
	return &Service{repo: repo, bus: bus, clock: clk}
}

// WithQuotaGuard enables the pre-flight AI quota check on StartRun.
func (s *Service) WithQuotaGuard(q QuotaGuard) *Service {
	s.quota = q
	return s
}

// WithUsageRecorder enables LLM token metering on CompleteRun.
func (s *Service) WithUsageRecorder(u UsageRecorder) *Service {
	s.usage = u
	return s
}

// WithModelInvoker enables ExecuteRun, which calls the configured model gateway
// and records the model output on the run. Without it, ExecuteRun returns 503.
func (s *Service) WithModelInvoker(m ModelInvoker) *Service {
	s.model = m
	return s
}

// WithMemory enables tenant hiring-memory context in agent prompts. Without it
// prompts carry only the run kind and input reference.
func (s *Service) WithMemory(m MemoryProvider) *Service {
	s.memory = m
	return s
}

// StartRun opens an agent run. Only recruiters/admins may start hiring agents.
func (s *Service) StartRun(ctx context.Context, kind domain.AgentKind, inputRef string, needsApproval bool) (*RunView, error) {
	p, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	if s.quota != nil {
		if err := s.quota.CheckAIQuota(ctx, string(tid)); err != nil {
			return nil, err
		}
	}
	r, err := domain.NewRun(string(tid), kind, inputRef, p.UserID, needsApproval, s.clock.Now())
	if err != nil {
		return nil, apperr.Invalid(err.Error())
	}
	if err := s.repo.Save(ctx, string(tid), r); err != nil {
		return nil, mapErr(err)
	}
	if err := s.publish(ctx, string(tid), r); err != nil {
		return nil, err
	}
	return toView(r), nil
}

// CompleteRun records model output and usage. It never approves.
func (s *Service) CompleteRun(ctx context.Context, runID, provider, model, outputRef, outputJSON string, promptTokens, completionTokens int) (*RunView, error) {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	r, err := s.repo.FindByID(ctx, string(tid), runID)
	if err != nil {
		return nil, mapErr(err)
	}
	if err := r.Complete(provider, model, outputRef, outputJSON, promptTokens, completionTokens, s.clock.Now()); err != nil {
		return nil, mapDomainErr(err)
	}
	if err := s.repo.Save(ctx, string(tid), r); err != nil {
		return nil, mapErr(err)
	}
	if err := s.publish(ctx, string(tid), r); err != nil {
		return nil, err
	}
	if s.usage != nil {
		// Meter what the model reported. The run id makes a retried completion
		// idempotent. A metering failure must not hide a stored run, so it is
		// only recorded when the store accepts it; callers can retry the same
		// idempotency key.
		_ = s.usage.RecordLLMTokens(ctx, string(tid), r.ID(), "agent:"+r.ID()+":complete", promptTokens+completionTokens)
	}
	return toView(r), nil
}

// ExecuteRun invokes the configured model for a running run and stores the
// output as an AI draft. It never approves and never changes a hiring outcome.
// A failed provider call marks the run failed only after the business write;
// the run stays running until a terminal result is stored.
func (s *Service) ExecuteRun(ctx context.Context, runID string) (*RunView, error) {
	_, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	if s.model == nil {
		return nil, apperr.Unavailable("MODEL_NOT_CONFIGURED", "configure LLM_PROVIDER/LLM_BASE_URL/LLM_API_KEY/LLM_MODEL to execute agent runs")
	}
	if s.quota != nil {
		if err := s.quota.CheckAIQuota(ctx, string(tid)); err != nil {
			return nil, err
		}
	}
	r, err := s.repo.FindByID(ctx, string(tid), runID)
	if err != nil {
		return nil, mapErr(err)
	}
	if r.Status() != domain.RunRunning {
		return nil, apperr.Conflict("agent run is not running")
	}
	// Tenant hiring memory is prompt context. A read failure aborts before the
	// model call: running without the tenant's own guardrails would silently
	// change the meaning of the draft.
	memory := []MemoryEntry(nil)
	if s.memory != nil {
		loaded, err := s.memory.ActiveMemory(ctx, string(tid), 20)
		if err != nil {
			return nil, apperr.Internal(err)
		}
		memory = loaded
	}
	result, err := s.model.Invoke(ctx, ModelRequest{
		TenantID: string(tid), Kind: r.Kind(),
		Messages: agentPrompt(r.Kind(), r.InputRef(), memory),
		JSONMode: true,
	})
	if err != nil {
		// The provider failed; mark the run failed so it is not stuck running.
		if failErr := r.Fail("model invocation failed", s.clock.Now()); failErr == nil {
			_ = s.repo.Save(ctx, string(tid), r)
			_ = s.publish(ctx, string(tid), r)
		}
		return nil, mapModelErr(err)
	}
	if err := r.Complete(result.Provider, result.Model, "", result.Content, result.PromptTokens, result.CompletionTokens, s.clock.Now()); err != nil {
		return nil, mapDomainErr(err)
	}
	if err := s.repo.Save(ctx, string(tid), r); err != nil {
		return nil, mapErr(err)
	}
	if err := s.publish(ctx, string(tid), r); err != nil {
		return nil, err
	}
	if s.usage != nil {
		_ = s.usage.RecordLLMTokens(ctx, string(tid), r.ID(), "agent:"+r.ID()+":complete", result.PromptTokens+result.CompletionTokens)
	}
	return toView(r), nil
}

// agentPrompt builds the prompt for one agent kind. Inputs are references only;
// the caller supplies content through dedicated workflow adapters (not
// implemented yet). Tenant hiring memory is included as context when present.
// The prompt never asks for a hire/reject decision and forbids fabrication.
func agentPrompt(kind domain.AgentKind, inputRef string, memory []MemoryEntry) []ModelMessage {
	system := "You are an evidence assistant for InterviewOS. You never make hiring decisions. Return strictly JSON; do not invent facts or quotes."
	user := "Agent: " + string(kind) + "\nInput reference: " + inputRef + "\nReturn a structured JSON draft with a summary and an items array."
	if len(memory) > 0 {
		// Memory is human-curated tenant guidance, not candidate data. It is
		// context only: the system message still forbids decisions and invention.
		var b strings.Builder
		b.WriteString(user)
		b.WriteString("\nTenant hiring memory (human-curated context; follow these standards when they apply):")
		for _, m := range memory {
			b.WriteString("\n- [")
			b.WriteString(m.Kind)
			b.WriteString("] ")
			b.WriteString(m.Title)
			b.WriteString(": ")
			b.WriteString(m.Content)
		}
		user = b.String()
	}
	return []ModelMessage{{Role: "system", Content: system}, {Role: "user", Content: user}}
}

func mapModelErr(err error) error {
	switch {
	case errors.Is(err, ErrModelUnavailable):
		return apperr.Unavailable("MODEL_NOT_CONFIGURED", "model gateway is not configured")
	case errors.Is(err, context.DeadlineExceeded):
		return apperr.GatewayTimeout("MODEL_TIMEOUT", "model provider timed out")
	default:
		return apperr.BadGateway("MODEL_UPSTREAM_ERROR", "model provider call failed")
	}
}

// ListRuns returns the tenant's agent runs, newest first. Read access follows
// the Node product: admins, recruiters and auditors may inspect runs (auditors
// read-only); interviewers and observers may not, and machine credentials have
// no read scope for runs.
func (s *Service) ListRuns(ctx context.Context, limit int) ([]RunView, error) {
	if _, _, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter, auth.RoleAuditor); err != nil {
		return nil, err
	}
	_, tid, err := auth.Guard(ctx)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.repo.List(ctx, string(tid), limit)
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]RunView, 0, len(rows))
	for _, r := range rows {
		out = append(out, *toView(r))
	}
	return out, nil
}

// GetRun returns one run with its output, model usage, steps and approval
// record. It never exposes a way to approve or to change the hiring outcome.
func (s *Service) GetRun(ctx context.Context, runID string) (*RunView, error) {
	if _, _, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter, auth.RoleAuditor); err != nil {
		return nil, err
	}
	_, tid, err := auth.Guard(ctx)
	if err != nil {
		return nil, err
	}
	r, err := s.repo.FindByID(ctx, string(tid), runID)
	if err != nil {
		return nil, mapErr(err)
	}
	return toView(r), nil
}

// Decide records a human approval or rejection. The actor is taken from the
// verified principal, never from the request body.
func (s *Service) Decide(ctx context.Context, runID string, approve bool) (*RunView, error) {
	p, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleRecruiter)
	if err != nil {
		return nil, err
	}
	r, err := s.repo.FindByID(ctx, string(tid), runID)
	if err != nil {
		return nil, mapErr(err)
	}
	if approve {
		err = r.Approve(p.UserID, s.clock.Now())
	} else {
		err = r.Reject(p.UserID, s.clock.Now())
	}
	if err != nil {
		return nil, mapDomainErr(err)
	}
	if err := s.repo.Save(ctx, string(tid), r); err != nil {
		return nil, mapErr(err)
	}
	if err := s.publish(ctx, string(tid), r); err != nil {
		return nil, err
	}
	return toView(r), nil
}

func (s *Service) publish(ctx context.Context, tenantID string, r *domain.AgentRun) error {
	if s.bus == nil {
		r.ClearEvents()
		return nil
	}
	for _, ev := range r.Events() {
		env := events.Envelope{TenantID: tenantID, Name: ev.Name, OccurredAt: ev.OccurredAt, Payload: ev.Payload, Metadata: auth.EventMetadata(ctx)}
		if err := s.bus.Publish(ctx, env); err != nil {
			return apperr.Internal(err)
		}
	}
	r.ClearEvents()
	return nil
}

func mapErr(err error) error {
	if errors.Is(err, domain.ErrNotFound) {
		return apperr.NotFound("agent run not found")
	}
	if errors.Is(err, domain.ErrVersionConflict) {
		return apperr.Conflict("agent run modified concurrently")
	}
	return apperr.Internal(err)
}

func mapDomainErr(err error) error {
	switch {
	case errors.Is(err, domain.ErrInvalidTransition):
		return apperr.Conflict(err.Error())
	case errors.Is(err, domain.ErrInvalidInput):
		return apperr.Invalid(err.Error())
	default:
		return apperr.Invalid(err.Error())
	}
}

type RunView struct {
	ID               string     `json:"id"`
	Kind             string     `json:"kind"`
	Status           string     `json:"status"`
	NeedsApproval    bool       `json:"needs_approval"`
	InputRef         string     `json:"input_ref"`
	OutputRef        string     `json:"output_ref,omitempty"`
	OutputJSON       string     `json:"output_json,omitempty"`
	Provider         string     `json:"provider,omitempty"`
	Model            string     `json:"model,omitempty"`
	PromptTokens     int        `json:"prompt_tokens"`
	CompletionTokens int        `json:"completion_tokens"`
	CreatedBy        string     `json:"created_by,omitempty"`
	ApprovedBy       string     `json:"approved_by,omitempty"`
	RejectedBy       string     `json:"rejected_by,omitempty"`
	DecisionAt       *time.Time `json:"decision_at,omitempty"`
	Steps            []StepView `json:"steps"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

// StepView is one recorded tool/model step. Steps carry names, status and
// counts only; raw candidate content is never stored in a step.
type StepView struct {
	Name      string     `json:"name"`
	Status    string     `json:"status"`
	Detail    string     `json:"detail,omitempty"`
	StartedAt time.Time  `json:"started_at"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
}

func toView(r *domain.AgentRun) *RunView {
	steps := make([]StepView, 0, len(r.Steps()))
	for _, st := range r.Steps() {
		steps = append(steps, StepView{Name: st.Name, Status: st.Status, Detail: st.Detail, StartedAt: st.StartedAt, EndedAt: st.EndedAt})
	}
	return &RunView{
		ID: r.ID(), Kind: string(r.Kind()), Status: string(r.Status()), NeedsApproval: r.NeedsApproval(),
		InputRef: r.InputRef(), OutputRef: r.OutputRef(), OutputJSON: r.OutputJSON(),
		Provider: r.Provider(), Model: r.Model(), PromptTokens: r.PromptTokens(), CompletionTokens: r.CompletionTokens(),
		CreatedBy: r.CreatedBy(), ApprovedBy: r.ApprovedBy(), RejectedBy: r.RejectedBy(), DecisionAt: r.DecisionAt(),
		Steps: steps, CreatedAt: r.CreatedAt(), UpdatedAt: r.UpdatedAt(),
	}
}
