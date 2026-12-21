// Package integration wires bounded contexts together for the modular-monolith
// build. Cross-context reactions are event subscribers (the same contract a
// transactional outbox + Kafka will implement in production); no context reaches
// into another context's repositories.
package integration

import (
	"context"
	"errors"
	"strings"
	"sync"

	agentmem "github.com/anrror/Hiring/go/internal/agent/adapters/memory"
	agentapp "github.com/anrror/Hiring/go/internal/agent/application"
	agentdomain "github.com/anrror/Hiring/go/internal/agent/domain"
	auditapp "github.com/anrror/Hiring/go/internal/audit/application"
	auditdomain "github.com/anrror/Hiring/go/internal/audit/domain"
	billingapp "github.com/anrror/Hiring/go/internal/billing/application"
	evidencemem "github.com/anrror/Hiring/go/internal/evidence/adapters/memory"
	evidenceapp "github.com/anrror/Hiring/go/internal/evidence/application"
	interviewmem "github.com/anrror/Hiring/go/internal/interview/adapters/memory"
	interviewapp "github.com/anrror/Hiring/go/internal/interview/application"
	memorymem "github.com/anrror/Hiring/go/internal/memory/adapters/memory"
	memoryapp "github.com/anrror/Hiring/go/internal/memory/application"
	notificationmem "github.com/anrror/Hiring/go/internal/notifications/adapters/memory"
	notificationapp "github.com/anrror/Hiring/go/internal/notifications/application"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/events"
	"github.com/anrror/Hiring/go/internal/platform/metrics"
	"github.com/anrror/Hiring/go/internal/platform/outbox"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
	recruitingmem "github.com/anrror/Hiring/go/internal/recruiting/adapters/memory"
	recruitingapp "github.com/anrror/Hiring/go/internal/recruiting/application"
	tenantmem "github.com/anrror/Hiring/go/internal/tenant/adapters/memory"
	tenantapp "github.com/anrror/Hiring/go/internal/tenant/application"
)

// System is the composed modular monolith: real application services over
// in-memory adapters, one event bus and one audit service. Adapters are
// replaceable; the composition root is the only place that knows concrete types.
//
// Application services write domain events into an outbox; a dispatcher drains
// the outbox into the in-process downstream bus. Production swaps the outbox
// store for PostgreSQL and the downstream bus for Kafka without changing
// application code.
type System struct {
	Bus           *events.MemoryBus
	Outbox        *outbox.Publisher
	OutboxStore   *outbox.MemoryStore
	Audit         *auditapp.Service
	Billing       *billingapp.Service
	Tenants       *tenantapp.Service
	Recruiting    *recruitingapp.Service
	Interview     *interviewapp.Service
	Evidence      *evidenceapp.Service
	Agent         *agentapp.Service
	Memory        *memoryapp.Service
	Notifications *notificationapp.Service
	Clock         clock.Clock
	// resolvePublicTenant maps a public careers tenant reference (slug or id)
	// to the tenant id. It powers the public-application UnitOfWork, which must
	// open a transaction bound to that tenant. Nil in tests that do not wire it.
	resolvePublicTenant func(ctx context.Context, slugOrID string) (string, error)

	// metrics is optional; when set the event consumers record low-cardinality
	// counters (event name, consumed/failed). It carries no tenant or user labels.
	metrics *metrics.Registry

	mu   sync.Mutex
	seen map[string]bool // idempotency for audit consumers
}

// WithMetrics attaches a metrics registry to the composed system.
func (s *System) WithMetrics(reg *metrics.Registry) *System {
	s.metrics = reg
	return s
}

func (s *System) countEvent(name string, failed bool) {
	if s.metrics == nil {
		return
	}
	labels := map[string]string{"event": name}
	if failed {
		s.metrics.Inc("ios_events_failed_total", labels)
	} else {
		s.metrics.Inc("ios_events_consumed_total", labels)
	}
}

// NewSystem builds the composed system with an in-process outbox that auto-
// drains synchronously. Cross-context consumers subscribe to the downstream bus
// with an idempotent handler (event id is retried/replayed on failure).
func NewSystem(clk clock.Clock) *System {
	if clk == nil {
		clk = clock.System{}
	}
	downstream := events.NewMemoryBus()
	outboxStore := outbox.NewMemoryStore()
	publisher := outbox.NewPublisher(outboxStore, func(ctx context.Context, env events.Envelope) error {
		return downstream.Publish(ctx, env)
	}, true)
	recStore := recruitingmem.NewStore()
	tenantRepo := tenantmem.NewRepo()
	auditSvc := auditapp.NewService(auditapp.NewMemoryRepo(), clk)
	billingSvc := billingapp.NewService(billingapp.NewMemoryUsage(), clk).WithQuotaAuditor(newTenantAuditor(auditSvc)).WithEventBus(publisher)
	interviewSvc := interviewapp.NewService(interviewapp.Options{Repo: interviewmem.NewSessionRepo(), Transcripts: interviewmem.NewTranscriptRepo(), Rubrics: interviewmem.NewRubricRepo(), Bus: publisher, Clock: clk})
	memorySvc := memoryapp.NewService(memorymem.NewStore(), clk).WithEventBus(publisher)
	notificationSvc := notificationapp.NewService(notificationmem.NewStore(), clk).WithEventBus(publisher)
	sys := &System{
		Bus:         downstream,
		Outbox:      publisher,
		OutboxStore: outboxStore,
		Audit:       auditSvc,
		Billing:     billingSvc,
		Tenants:     tenantapp.NewService(tenantRepo, clk).WithAuditor(newTenantAuditor(auditSvc)),
		Recruiting: recruitingapp.NewService(recruitingapp.Options{
			Jobs: recStore.Jobs(), Cands: recStore.Candidates(), Apps: recStore.Applications(), Offers: recStore.Offers(),
			Consents: recStore.Consents(), PublicTenants: newPublicTenantResolver(tenantRepo), Bus: publisher, Clock: clk,
		}),
		Interview:     interviewSvc,
		Memory:        memorySvc,
		Notifications: notificationSvc,
		Evidence:      evidenceapp.NewService(evidenceapp.Options{Repo: evidencemem.NewEvalRepo(), Bus: publisher, Clock: clk, Consent: newSessionConsent(interviewSvc), Transcript: newSessionTranscript(interviewSvc), Rubric: newSessionRubric(interviewSvc), Sessions: newSessionAccess(interviewSvc)}),
		Agent: agentapp.NewService(agentmem.NewRunRepo(), publisher, clk).
			WithQuotaGuard(newAgentQuota(billingSvc)).
			WithUsageRecorder(newAgentUsage(billingSvc)).
			WithMemory(newAgentMemory(memorySvc)),
		Clock: clk,
		seen:  map[string]bool{},
	}
	downstream.Subscribe("*", sys.auditConsumer)
	downstream.Subscribe("recruiting.application_stage_changed", sys.onApplicationStageChanged)
	downstream.Subscribe("interview.consent_withdrawn", sys.onConsentWithdrawn)
	sys.resolvePublicTenant = func(ctx context.Context, slugOrID string) (string, error) {
		loaded, err := tenantRepo.PublicFind(ctx, slugOrID)
		if err != nil {
			return "", err
		}
		return loaded.Tenant.ID(), nil
	}
	return sys
}

// ResolvePublicTenantID resolves a public careers tenant reference to its id so
// transport can open the tenant's UnitOfWork for a public application.
func (s *System) ResolvePublicTenantID(ctx context.Context, slugOrID string) (string, error) {
	if s.resolvePublicTenant == nil {
		return "", errors.New("integration: public tenant resolver not configured")
	}
	return s.resolvePublicTenant(ctx, slugOrID)
}

// auditConsumer writes every tenant event into the append-only audit chain.
// The subscription is wildcarded in this in-process build; production replaces
// it with per-topic Kafka consumers and an idempotent outbox table.
func (s *System) auditConsumer(ctx context.Context, env events.Envelope) error {
	if env.TenantID == "" || env.Name == "" {
		return nil
	}
	key := env.TenantID + "|" + env.ID + "|" + env.Name
	s.mu.Lock()
	if s.seen[key] {
		s.mu.Unlock()
		return nil
	}
	s.mu.Unlock()
	actorType, actorID := auditActorFromEnvelope(env)
	if err := s.Audit.Record(ctx, env.TenantID, actorType, actorID, env.Name,
		entityTypeOf(env.Name), entityIDOf(env.Name, env.Payload), metadataOf(env.Payload)); err != nil {
		// Do not mark the event as seen when the audit write failed: the outbox
		// dispatcher will retry delivery, and this consumer must then try again.
		s.countEvent(env.Name, true)
		return err
	}
	s.mu.Lock()
	s.seen[key] = true
	s.mu.Unlock()
	s.countEvent(env.Name, false)
	return nil
}

// onApplicationStageChanged is a placeholder reaction: it verifies the tenant
// scope on the envelope before doing anything. Real reactions (notification,
// analytics) subscribe here without reading another context's database.
func (s *System) onApplicationStageChanged(ctx context.Context, env events.Envelope) error {
	if _, err := events.NeedTenant(env); err != nil {
		return err
	}
	return nil
}

// onConsentWithdrawn deletes every evaluation derived from the session once the
// candidate withdraws consent. The audit chain is append-only and keeps the
// withdrawal record; AI-derived scorecards must not survive revoked consent.
func (s *System) onConsentWithdrawn(ctx context.Context, env events.Envelope) error {
	if _, err := events.NeedTenant(env); err != nil {
		return err
	}
	m, ok := env.Payload.(map[string]any)
	if !ok {
		return nil
	}
	sessionID, _ := m["session_id"].(string)
	if sessionID == "" {
		return nil
	}
	if _, err := s.Evidence.PurgeForSession(ctx, env.TenantID, sessionID); err != nil {
		return err
	}
	// Candidate speech must not survive withdrawn consent either. The transcript
	// purge runs after the evaluation purge (evaluations quote transcripts, so
	// they are removed first); both are idempotent and retried by the outbox on
	// failure.
	if _, err := s.Interview.PurgeTranscripts(ctx, env.TenantID, sessionID); err != nil {
		return err
	}
	return nil
}

// auditActorFromEnvelope resolves the actor that caused the event. Domain
// events carry actor_type/actor_id metadata (added by the application services
// from the authenticated principal); events without it are system-generated
// (for example scheduled jobs or internal workflows).
func auditActorFromEnvelope(env events.Envelope) (auditdomain.ActorType, string) {
	actorType := auditdomain.ActorType(env.Metadata[events.MetaActorType])
	actorID := env.Metadata[events.MetaActorID]
	switch actorType {
	case auditdomain.ActorUser, auditdomain.ActorAI, auditdomain.ActorCandidate,
		auditdomain.ActorSystem, auditdomain.ActorAPIKey, auditdomain.ActorSCIM:
		if actorID == "" && actorType == auditdomain.ActorSystem {
			actorID = "system"
		}
		return actorType, actorID
	default:
		return auditdomain.ActorSystem, "system"
	}
}

func entityTypeOf(event string) string {
	parts := strings.SplitN(event, ".", 2)
	if len(parts) == 2 {
		return parts[0]
	}
	return "unknown"
}

// entityIDOf resolves the entity an audit row points at. Many events carry
// several ids (an application event carries application_id, job_id and
// candidate_id), so the event name picks the primary key; a generic fallback
// keeps older or unknown events working. Without the event-name mapping an
// application event would be filed under the job id, making the audit trail
// point at the wrong aggregate.
func entityIDOf(event string, payload any) string {
	m, ok := payload.(map[string]any)
	if !ok {
		return ""
	}
	if key := primaryEntityKey(event); key != "" {
		if v, ok := m[key].(string); ok && v != "" {
			return v
		}
	}
	for _, key := range []string{"session_id", "job_id", "application_id", "offer_id", "evaluation_id", "run_id", "candidate_id", "api_key_id", "membership_id", "user_id",
		"subscription_id", "invoice_id", "intent_id", "refund_id", "memory_id", "notification_id"} {
		if v, ok := m[key].(string); ok && v != "" {
			return v
		}
	}
	return ""
}

// primaryEntityKey maps an event name to the payload key holding its aggregate
// id. Domain events are named "<context>.<aggregate or action>".
func primaryEntityKey(event string) string {
	parts := strings.SplitN(event, ".", 2)
	if len(parts) != 2 {
		return ""
	}
	action := parts[1]
	// The Notifications actions are "queued"/"sent" rather than a prefixed
	// aggregate name, so they map by context prefix here.
	if parts[0] == "notification" {
		return "notification_id"
	}
	switch {
	case strings.HasPrefix(action, "session_"), strings.HasPrefix(action, "consent_"),
		action == "review_started", action == "transcript_added", strings.HasPrefix(action, "observer_"):
		return "session_id"
	case strings.HasPrefix(action, "rubric_"):
		return "rubric_id"
	case strings.HasPrefix(action, "job_"):
		return "job_id"
	case strings.HasPrefix(action, "offer_"):
		return "offer_id"
	case action == "candidate_created":
		return "candidate_id"
	case strings.HasPrefix(action, "application_"):
		return "application_id"
	case strings.HasPrefix(action, "evaluation_"), action == "ai_draft_attached", action == "item_reviewed":
		return "evaluation_id"
	case strings.HasPrefix(action, "run_"):
		return "run_id"
	case strings.HasPrefix(action, "api_key_"):
		return "api_key_id"
	case strings.HasPrefix(action, "membership_"), action == "role_changed":
		return "membership_id"
	case strings.HasPrefix(action, "user_"), strings.HasPrefix(action, "mfa_"), action == "platform_admin_granted":
		return "user_id"
	case strings.HasPrefix(action, "subscription_"):
		return "subscription_id"
	case strings.HasPrefix(action, "invoice_"):
		return "invoice_id"
	case strings.HasPrefix(action, "payment_intent_"), action == "payment_confirmed":
		return "intent_id"
	case strings.HasPrefix(action, "refund_"):
		return "refund_id"
	case strings.HasPrefix(action, "hiring_memory."), strings.HasPrefix(action, "memory_"):
		return "memory_id"
	}
	return ""
}

func metadataOf(payload any) map[string]any {
	if m, ok := payload.(map[string]any); ok {
		// Copy only scalar-safe metadata fields; never store transcript text or
		// candidate contact details in the audit payload.
		out := map[string]any{}
		for _, k := range []string{"agent", "scopes", "stage", "role", "from", "to", "approver", "reviewer", "reason",
			"plan_id", "reference", "amount_fen", "kind", "title", "active",
			"template", "ref_type", "ref_id"} {
			if v, ok := m[k]; ok {
				out[k] = v
			}
		}
		return out
	}
	return nil
}

// ContextFor builds an authenticated context for a tenant member. It mirrors
// what the HTTP/gRPC transport does after verifying a session; tests and the
// local CLI use it as the transport stand-in.
func ContextFor(userID, tenantID, role string) context.Context {
	ctx := tenant.With(context.Background(), tenant.ID(tenantID))
	return auth.With(ctx, auth.Principal{UserID: userID, TenantID: tenant.ID(tenantID), Role: auth.Role(role)})
}

// Keep the agent domain import meaningful: agent flows are exercised through
// the composed Agent service.
var _ = agentdomain.AgentScreening
