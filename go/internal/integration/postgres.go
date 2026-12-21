package integration

import (
	"context"
	"time"

	agentpg "github.com/anrror/Hiring/go/internal/agent/adapters/postgres"
	agentapp "github.com/anrror/Hiring/go/internal/agent/application"
	auditpg "github.com/anrror/Hiring/go/internal/audit/adapters/postgres"
	auditapp "github.com/anrror/Hiring/go/internal/audit/application"
	auditdomain "github.com/anrror/Hiring/go/internal/audit/domain"
	billingpg "github.com/anrror/Hiring/go/internal/billing/adapters/postgres"
	billingapp "github.com/anrror/Hiring/go/internal/billing/application"
	evidencepg "github.com/anrror/Hiring/go/internal/evidence/adapters/postgres"
	evidenceapp "github.com/anrror/Hiring/go/internal/evidence/application"
	interviewpg "github.com/anrror/Hiring/go/internal/interview/adapters/postgres"
	interviewapp "github.com/anrror/Hiring/go/internal/interview/application"
	memorypg "github.com/anrror/Hiring/go/internal/memory/adapters/postgres"
	memoryapp "github.com/anrror/Hiring/go/internal/memory/application"
	notificationpg "github.com/anrror/Hiring/go/internal/notifications/adapters/postgres"
	notificationapp "github.com/anrror/Hiring/go/internal/notifications/application"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/events"
	"github.com/anrror/Hiring/go/internal/platform/outbox"
	pgadapter "github.com/anrror/Hiring/go/internal/platform/postgres"
	recruitingpg "github.com/anrror/Hiring/go/internal/recruiting/adapters/postgres"
	recruitingapp "github.com/anrror/Hiring/go/internal/recruiting/application"
	tenantpg "github.com/anrror/Hiring/go/internal/tenant/adapters/postgres"
	tenantapp "github.com/anrror/Hiring/go/internal/tenant/application"
)

// NewPostgresSystem composes the same application services over PostgreSQL
// repositories with an in-memory outbox (dev convenience). The only difference
// from NewSystem is the adapter wiring; this is the composition-root proof that
// the domain ports are infrastructure agnostic.
func NewPostgresSystem(db *pgadapter.DB, clk clock.Clock) *System {
	if clk == nil {
		clk = clock.System{}
	}
	downstream := events.NewMemoryBus()
	outboxStore := outbox.NewMemoryStore()
	publisher := outbox.NewPublisher(outboxStore, func(ctx context.Context, env events.Envelope) error {
		return downstream.Publish(ctx, env)
	}, true)
	recRepos := recruitingpg.NewRepos(db)
	tenantRepo := tenantpg.NewRepo(db)
	auditSvc := auditapp.NewService(auditpg.NewRepo(db), clk)
	billingSvc := billingapp.NewPersistentService(billingpg.NewUsageStore(db), billingpg.NewStore(db), clk).WithQuotaAuditor(newTenantAuditor(auditSvc)).WithEventBus(publisher)
	memorySvc := memoryapp.NewService(memorypg.NewStore(db), clk).WithEventBus(publisher)
	interviewSvc := interviewapp.NewService(interviewapp.Options{Repo: interviewpg.NewSessionRepo(db), Transcripts: interviewpg.NewTranscriptRepo(db), Rubrics: interviewpg.NewRubricRepo(db), Bus: publisher, Clock: clk})
	notificationSvc := notificationapp.NewService(notificationpg.NewStore(db), clk).WithEventBus(publisher)
	sys := &System{
		Bus:         downstream,
		Outbox:      publisher,
		OutboxStore: outboxStore,
		Audit:       auditSvc,
		Billing:     billingSvc,
		Tenants:     tenantapp.NewService(tenantRepo, clk).WithAuditor(newTenantAuditor(auditSvc)),
		Recruiting: recruitingapp.NewService(recruitingapp.Options{
			Jobs: recRepos.Jobs, Cands: recRepos.Cands, Apps: recRepos.Apps, Offers: recRepos.Offers,
			Consents: recRepos.Consents, PublicTenants: newPublicTenantResolver(tenantRepo), Bus: publisher, Clock: clk,
		}),
		Interview: interviewSvc,
		Evidence:  evidenceapp.NewService(evidenceapp.Options{Repo: evidencepg.NewEvalRepo(db), Bus: publisher, Clock: clk, Consent: newSessionConsent(interviewSvc), Transcript: newSessionTranscript(interviewSvc), Rubric: newSessionRubric(interviewSvc), Sessions: newSessionAccess(interviewSvc)}),
		Agent: agentapp.NewService(agentpg.NewRunRepo(db), publisher, clk).
			WithQuotaGuard(newAgentQuota(billingSvc)).
			WithUsageRecorder(newAgentUsage(billingSvc)).
			WithMemory(newAgentMemory(memorySvc)),
		Memory:        memorySvc,
		Notifications: notificationSvc,
		Clock:         clk,
		seen:          map[string]bool{},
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

// NewPostgresSystemDurable composes the application services with a durable
// PostgreSQL outbox. appDB is the tenant-scoped application pool; dispatchDB is
// the dispatcher role that may read pending outbox rows across tenants. When
// autoDrain is false, call Drain on the returned System's durable publisher (or
// run Run in a worker) to deliver events.
func NewPostgresSystemDurable(appDB, dispatchDB *pgadapter.DB, clk clock.Clock, autoDrain bool) *System {
	if clk == nil {
		clk = clock.System{}
	}
	downstream := events.NewMemoryBus()
	pgStore := outbox.NewPostgresStore(appDB, dispatchDB)
	publisher := outbox.NewPublisher(pgStore, func(ctx context.Context, env events.Envelope) error {
		return downstream.Publish(ctx, env)
	}, autoDrain)
	recRepos := recruitingpg.NewRepos(appDB)
	tenantRepo := tenantpg.NewRepo(appDB)
	auditSvc := auditapp.NewService(auditpg.NewRepo(appDB), clk)
	billingSvc := billingapp.NewPersistentService(billingpg.NewUsageStore(appDB), billingpg.NewStore(appDB), clk).WithQuotaAuditor(newTenantAuditor(auditSvc)).WithEventBus(publisher)
	memorySvc := memoryapp.NewService(memorypg.NewStore(appDB), clk).WithEventBus(publisher)
	interviewSvc := interviewapp.NewService(interviewapp.Options{Repo: interviewpg.NewSessionRepo(appDB), Transcripts: interviewpg.NewTranscriptRepo(appDB), Rubrics: interviewpg.NewRubricRepo(appDB), Bus: publisher, Clock: clk})
	notificationSvc := notificationapp.NewService(notificationpg.NewStore(appDB), clk).WithEventBus(publisher)
	sys := &System{
		Bus:         downstream,
		Outbox:      publisher.WithWorker("", 30*time.Second, 10),
		OutboxStore: nil, // durable PG store; memory accessor is not applicable
		Audit:       auditSvc,
		Billing:     billingSvc,
		Tenants:     tenantapp.NewService(tenantRepo, clk).WithAuditor(newTenantAuditor(auditSvc)),
		Recruiting: recruitingapp.NewService(recruitingapp.Options{
			Jobs: recRepos.Jobs, Cands: recRepos.Cands, Apps: recRepos.Apps, Offers: recRepos.Offers,
			Consents: recRepos.Consents, PublicTenants: newPublicTenantResolver(tenantRepo), Bus: publisher, Clock: clk,
		}),
		Interview: interviewSvc,
		Evidence:  evidenceapp.NewService(evidenceapp.Options{Repo: evidencepg.NewEvalRepo(appDB), Bus: publisher, Clock: clk, Consent: newSessionConsent(interviewSvc), Transcript: newSessionTranscript(interviewSvc), Rubric: newSessionRubric(interviewSvc), Sessions: newSessionAccess(interviewSvc)}),
		Agent: agentapp.NewService(agentpg.NewRunRepo(appDB), publisher, clk).
			WithQuotaGuard(newAgentQuota(billingSvc)).
			WithUsageRecorder(newAgentUsage(billingSvc)).
			WithMemory(newAgentMemory(memorySvc)),
		Memory:        memorySvc,
		Notifications: notificationSvc,
		Clock:         clk,
		seen:          map[string]bool{},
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

// Audit consumer for the PG-backed system: the audit service is already
// PostgreSQL-backed, so no change is needed. Keep the compile-time assertion
// that Audit implements the consumer used above.
var _ = auditdomain.ActorSystem
