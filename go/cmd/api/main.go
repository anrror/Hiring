// Command api starts the Go modular-monolith HTTP API (REST transport over the
// DDD application services). Adapters are chosen at startup:
//
//	In-memory mode (default): useful for local demos and tests.
//	PostgreSQL mode: set DATABASE_URL (ios_app role). Set DATABASE_DISPATCH_URL
//	(ios_outbox_dispatcher role) to enable the durable outbox with a background
//	dispatcher; without it the in-process outbox is used.
//
// Migrations are applied separately (cmd/migrate) and the tenant rows must
// exist before bootstrapping users.
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	identitymem "github.com/anrror/Hiring/go/internal/identity/adapters/memory"
	identitypg "github.com/anrror/Hiring/go/internal/identity/adapters/postgres"
	identityapp "github.com/anrror/Hiring/go/internal/identity/application"
	"github.com/anrror/Hiring/go/internal/integration"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/metrics"
	"github.com/anrror/Hiring/go/internal/platform/modelgateway/openaicompat"
	pgadapter "github.com/anrror/Hiring/go/internal/platform/postgres"
	tenantmem "github.com/anrror/Hiring/go/internal/tenant/adapters/memory"
	tenantpg "github.com/anrror/Hiring/go/internal/tenant/adapters/postgres"
	"github.com/anrror/Hiring/go/internal/transport/httpapi"
)

func main() {
	addr := os.Getenv("ADDR")
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	clk := clock.System{}
	// rootCtx governs background workers (the outbox dispatcher). Cancelling it
	// stops them before the database pools are closed.
	rootCtx, stopWorkers := context.WithCancel(context.Background())
	defer stopWorkers()
	appDB, dispatchDB, sys, dispatcherDone := buildSystem(rootCtx, clk)
	withModelGateway(sys)
	ident := buildIdentity(appDB)
	if sys != nil && sys.Outbox != nil {
		ident.WithEventBus(sys.Outbox)
	}
	seedDevAdmin(ident)
	seedPlatformAdmin(ident)

	// Metrics: process-level registry. /metrics is protected by METRICS_TOKEN
	// (Bearer) or, when unset, by a platform admin session.
	metricsReg := metrics.NewRegistry()
	sys.WithMetrics(metricsReg)
	handler := httpapi.New(sys, ident)
	if base := os.Getenv("PUBLIC_BASE_URL"); base != "" {
		handler = handler.WithPublicBaseURL(base)
	}
	handler = handler.WithMetrics(metricsReg).
		WithMetricsCollector(func(ctx context.Context, r *metrics.Registry) {
			if sys.Outbox != nil {
				if n, err := sys.Outbox.PendingCount(ctx); err == nil && n >= 0 {
					r.SetGauge("ios_outbox_pending", float64(n), nil)
				}
			}
		})
	// Readiness: /api/health is liveness; /api/ready also pings the database
	// when one is configured. Runtime info is non-sensitive (mode only).
	if appDB != nil {
		handler.WithReadiness(appDB.Ping)
	}
	mode := "in-memory"
	if appDB != nil {
		mode = "postgres"
	}
	if appDB != nil && dispatchDB != nil {
		mode = "postgres-durable"
	}
	handler.WithRuntimeInfo(func() map[string]any {
		info := map[string]any{"mode": mode}
		if os.Getenv("LLM_PROVIDER") != "" {
			info["model_gateway"] = "configured"
		}
		return info
	})
	if appDB != nil && dispatchDB != nil {
		// Only durable mode is transactionally consistent: the outbox row is
		// written in the same transaction as the aggregate. In the mixed mode
		// (PG repositories + in-memory auto-draining outbox) a rollback could
		// not retract an already-delivered event, so the UnitOfWork is not
		// enabled there.
		handler.WithUnitOfWork(appDB.RunTenant)
		// Public applications are unauthenticated but still need the tenant
		// transaction (candidate + application + consent + outbox atomically).
		handler.WithPublicTenantResolver(sys.ResolvePublicTenantID)
	}
	srv := &http.Server{
		Addr:              addr,
		Handler:           handler.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Printf("InterviewOS Go API listening on http://%s", addr)
		errCh <- srv.ListenAndServe()
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	select {
	case err := <-errCh:
		if err != nil && err != http.ErrServerClosed {
			log.Fatal(err)
		}
	case <-stop:
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			log.Fatal(err)
		}
	}
	// Stop background workers before closing the pools they use. The dispatcher
	// finishes its in-flight drain (or its ticker tick), then exits.
	stopWorkers()
	if dispatcherDone != nil {
		select {
		case <-dispatcherDone:
		case <-time.After(10 * time.Second):
			log.Printf("outbox dispatcher did not stop within 10s")
		}
	}
	if appDB != nil {
		appDB.Close()
	}
	if dispatchDB != nil {
		dispatchDB.Close()
	}
}

// buildSystem chooses adapters from the environment. It returns the app DB and
// dispatcher DB (nil in in-memory mode) so main can close them, plus a channel
// that closes when the outbox dispatcher has stopped (nil when no dispatcher
// runs). workerCtx stops the dispatcher on shutdown.
func buildSystem(workerCtx context.Context, clk clock.Clock) (*pgadapter.DB, *pgadapter.DB, *integration.System, <-chan struct{}) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		log.Printf("DATABASE_URL not set: running with in-memory adapters")
		return nil, nil, integration.NewSystem(clk), nil
	}
	ctx := context.Background()
	appDB, err := pgadapter.Open(ctx, dsn)
	if err != nil {
		log.Fatalf("open application database: %v", err)
	}
	dispatchDSN := os.Getenv("DATABASE_DISPATCH_URL")
	if dispatchDSN == "" {
		log.Printf("DATABASE_DISPATCH_URL not set: running with PostgreSQL repositories and a non-durable in-process outbox (no request transaction; not for production)")
		return appDB, nil, integration.NewPostgresSystem(appDB, clk), nil
	}
	dispatchDB, err := pgadapter.Open(ctx, dispatchDSN)
	if err != nil {
		appDB.Close()
		log.Fatalf("open dispatcher database: %v", err)
	}
	sys := integration.NewPostgresSystemDurable(appDB, dispatchDB, clk, false)
	// Multi-replica safe dispatcher: rows are leased with SKIP LOCKED and a
	// retry budget; exhausted rows become dead letters instead of looping.
	sys.Outbox.WithWorker("", 30*time.Second, 10)
	// Background dispatcher: drains pending events into the downstream bus. A
	// production deployment would run this as a separate worker process.
	done := make(chan struct{})
	go func() {
		defer close(done)
		sys.Outbox.Run(workerCtx, time.Second, func(err error) {
			log.Printf("outbox dispatch error: %v", err)
		})
	}()
	return appDB, dispatchDB, sys, done
}

// buildIdentity uses the PostgreSQL identity store when a database is
// available, otherwise the in-memory store. The production password hasher is
// always scrypt; SimpleHasher is test-only. The tenant directory wires lifecycle
// enforcement so a suspended or closed tenant cannot log in or use an existing
// session/API key.
func buildIdentity(db *pgadapter.DB) *identityapp.Service {
	hasher := identityapp.DefaultScryptParams()
	if db == nil {
		return identityapp.NewService(identitymem.NewStore(), hasher, clock.System{}).
			WithTenantDirectory(tenantmem.NewRepo()).
			WithLoginThrottle(identityapp.NewMemoryThrottle(5, 15*time.Minute, 15*time.Minute))
	}
	return identityapp.NewService(identitypg.NewStore(db), hasher, clock.System{}).
		WithTenantDirectory(tenantpg.NewRepo(db)).
		WithLoginThrottle(identitypg.NewThrottle(db, 5, 15*time.Minute, 15*time.Minute))
}

func seedDevAdmin(ident *identityapp.Service) {
	email := os.Getenv("DEV_ADMIN_EMAIL")
	if email == "" {
		return
	}
	password := os.Getenv("DEV_ADMIN_PASSWORD")
	if password == "" {
		log.Fatal("DEV_ADMIN_PASSWORD is required when DEV_ADMIN_EMAIL is set")
	}
	if _, err := ident.BootstrapTenant(context.Background(), identityapp.BootstrapRequest{
		TenantID: envOr("DEV_TENANT_ID", "tnt_demo"),
		Email:    email,
		Name:     "Dev Admin",
		Password: password,
	}); err != nil {
		log.Printf("seed admin skipped: %v", err)
	}
}

func seedPlatformAdmin(ident *identityapp.Service) {
	email := os.Getenv("DEV_PLATFORM_ADMIN_EMAIL")
	if email == "" {
		return
	}
	password := os.Getenv("DEV_PLATFORM_ADMIN_PASSWORD")
	if password == "" {
		log.Fatal("DEV_PLATFORM_ADMIN_PASSWORD is required when DEV_PLATFORM_ADMIN_EMAIL is set")
	}
	if _, err := ident.BootstrapPlatformAdmin(context.Background(), email, "Platform Admin", password); err != nil {
		log.Printf("platform admin seed skipped: %v", err)
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// withModelGateway wires the OpenAI-compatible model gateway only when it is
// fully configured (LLM_PROVIDER=openai plus base URL, key and model). Missing
// configuration leaves agent execution disabled with an explicit 503; the
// process never fabricates model output.
func withModelGateway(sys *integration.System) {
	provider := strings.ToLower(strings.TrimSpace(os.Getenv("LLM_PROVIDER")))
	if provider == "" || provider == "mock" {
		return
	}
	if provider != "openai" {
		log.Printf("LLM_PROVIDER %q is not supported by the Go model gateway; agent execution stays disabled", provider)
		return
	}
	temperature, err := strconv.ParseFloat(envOr("LLM_TEMPERATURE", "0.2"), 64)
	if err != nil {
		log.Fatalf("LLM_TEMPERATURE must be a number: %v", err)
	}
	maxTokens, err := strconv.Atoi(envOr("LLM_MAX_TOKENS", "0"))
	if err != nil || maxTokens < 0 {
		log.Fatalf("LLM_MAX_TOKENS must be a non-negative integer")
	}
	client, err := openaicompat.New(openaicompat.Config{
		BaseURL: os.Getenv("LLM_BASE_URL"), APIKey: os.Getenv("LLM_API_KEY"), Model: os.Getenv("LLM_MODEL"),
		Temperature: temperature, MaxTokens: maxTokens,
		RoleModels: map[string]string{
			"job_intake":      os.Getenv("LLM_MODEL_ORCHESTRATOR"),
			"review_agent":    os.Getenv("LLM_MODEL_EVIDENCE"),
			"screening_agent": os.Getenv("LLM_MODEL_AGENTS"),
			"sourcing_agent":  os.Getenv("LLM_MODEL_AGENTS"),
			"copilot":         os.Getenv("LLM_MODEL_AGENTS"),
		},
	})
	if err != nil {
		// Configuration is present but invalid: fail fast rather than silently
		// running without the provider the operator asked for.
		log.Fatalf("model gateway configuration: %v", err)
	}
	sys.WithModelGateway(client)
	log.Printf("model gateway enabled: provider=openai-compatible model=%s", os.Getenv("LLM_MODEL"))
}
