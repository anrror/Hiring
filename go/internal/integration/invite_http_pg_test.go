//go:build pgtest

package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	identitypg "github.com/anrror/Hiring/go/internal/identity/adapters/postgres"
	identityapp "github.com/anrror/Hiring/go/internal/identity/application"
	"github.com/anrror/Hiring/go/internal/integration"
	"github.com/anrror/Hiring/go/internal/platform/clock"
	"github.com/anrror/Hiring/go/internal/platform/postgres"
	"github.com/anrror/Hiring/go/internal/transport/httpapi"
)

// TestInterviewInviteHTTPOverPostgresWithUnitOfWork verifies the composed
// invite on real PostgreSQL with the durable outbox and the per-request
// UnitOfWork: POST /api/applications/{id}/interview-invite creates a session,
// a consent-link hash, a queued notification and the corresponding outbox rows
// in ONE tenant transaction; the candidate link resolves through the public
// consent endpoint and the notification is visible to the tenant's outbox.
func TestInterviewInviteHTTPOverPostgresWithUnitOfWork(t *testing.T) {
	ctx := context.Background()
	files, err := filepath.Glob("../../migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := postgres.Migrate(ctx, pgHTTPMigDSN, files...); err != nil {
		t.Fatal(err)
	}
	mig, err := postgres.Open(ctx, pgHTTPMigDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer mig.Close()
	suffix := time.Now().Format("150405.000000")
	tenantID := "tnt_inv_" + suffix
	slug := "inv-" + suffix
	if err := mig.WithTenant(ctx, tenantID, func(ctx context.Context, q postgres.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO tenants (id, slug, name, status, isolation, region) VALUES ($1,$2,$3,'active','pooled','cn-east')`, tenantID, slug, "Invite HTTP")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	appDB, err := postgres.Open(ctx, pgHTTPAppDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer appDB.Close()
	dispDB, err := postgres.Open(ctx, "postgres://ios_outbox_dispatcher:disp_pw@127.0.0.1:55432/interviewos?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	defer dispDB.Close()
	sys := integration.NewPostgresSystemDurable(appDB, dispDB, clock.System{}, false)
	ident := identityapp.NewService(identitypg.NewStore(appDB), identityapp.DefaultScryptParams(), clock.System{})
	srv := httpapi.New(sys, ident).WithUnitOfWork(appDB.RunTenant).WithPublicTenantResolver(sys.ResolvePublicTenantID).
		WithPublicBaseURL("https://careers.example")

	email := "invadmin-" + suffix + "@example.com"
	if _, err := ident.BootstrapTenant(ctx, identityapp.BootstrapRequest{TenantID: tenantID, Email: email, Name: "Invite Admin", Password: "secret123"}); err != nil {
		t.Fatalf("bootstrap admin: %v", err)
	}
	loginBody, _ := json.Marshal(map[string]any{"email": email, "password": "secret123", "tenant_id": tenantID})
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewReader(loginBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("login: %d %s", w.Code, w.Body.String())
	}
	var login struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &login)
	call := func(method, path string, body any) (int, map[string]any) {
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		r := httptest.NewRequest(method, path, bytes.NewReader(raw))
		if body != nil {
			r.Header.Set("Content-Type", "application/json")
		}
		r.AddCookie(&http.Cookie{Name: "ios_session", Value: login.Token})
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, r)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	public := func(method, path string) (int, map[string]any) {
		r := httptest.NewRequest(method, path, nil)
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, r)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	// A rubric and a job bound to it, then an application with a candidate email.
	rubricCode, rubric := call(http.MethodPost, "/api/rubrics", map[string]any{
		"name": "Invite Rubric", "competencies": []map[string]any{
			{"id": "c1", "name": "Problem solving", "anchors": map[string]string{"1": "poor", "2": "weak", "3": "ok", "4": "good", "5": "excellent"}},
		},
	})
	if rubricCode != http.StatusCreated {
		t.Fatalf("rubric: %d %v", rubricCode, rubric)
	}
	rubricID := rubric["id"].(string)
	jobCode, job := call(http.MethodPost, "/api/jobs", map[string]any{"title": "Invite Role", "headcount": 1, "jd": "JD", "rubric_id": rubricID})
	if jobCode != http.StatusCreated {
		t.Fatalf("job: %d %v", jobCode, job)
	}
	appCode, app := call(http.MethodPost, "/api/applications", map[string]any{
		"job_id": job["id"], "candidate_name": "Invite Person", "candidate_email": "inv-cand@example.com",
	})
	if appCode != http.StatusCreated {
		t.Fatalf("application: %d %v", appCode, app)
	}
	inviteCode, invite := call(http.MethodPost, "/api/applications/"+app["id"].(string)+"/interview-invite", map[string]any{})
	if inviteCode != http.StatusCreated {
		t.Fatalf("invite: %d %v", inviteCode, invite)
	}
	sessionID := invite["session_id"].(string)
	link := invite["candidate_link"].(string)
	notif := invite["notification"].(map[string]any)
	notifID := notif["id"].(string)

	// The session, its consent-link hash, the notification and three outbox
	// events must all be committed: the HTTP response is sent after commit.
	var sessionCount, notifCount, outboxCount int
	if err := appDB.WithTenant(ctx, tenantID, func(ctx context.Context, q postgres.Querier) error {
		if err := q.QueryRow(ctx, "SELECT count(*) FROM interview_sessions WHERE id=$1 AND tenant_id=$2 AND consent_token_hash IS NOT NULL", sessionID, tenantID).Scan(&sessionCount); err != nil {
			return err
		}
		if err := q.QueryRow(ctx, "SELECT count(*) FROM notifications WHERE id=$1 AND tenant_id=$2 AND status='queued' AND ref_type='session' AND ref_id=$3", notifID, tenantID, sessionID).Scan(&notifCount); err != nil {
			return err
		}
		return q.QueryRow(ctx, "SELECT count(*) FROM outbox WHERE tenant_id=$1 AND (name IN ('interview.session_created','interview.consent_link_rotated','notification.queued'))", tenantID).Scan(&outboxCount)
	}); err != nil {
		t.Fatal(err)
	}
	if sessionCount != 1 || notifCount != 1 || outboxCount < 3 {
		t.Fatalf("invite atomicity: session=%d notification=%d outbox=%d", sessionCount, notifCount, outboxCount)
	}

	// The candidate link is real: the anonymous public consent endpoint resolves
	// the token to the invited session.
	token := link[len("https://careers.example/consent/"):]
	code, view := public(http.MethodGet, "/api/public/consent/"+token)
	if code != http.StatusOK || view["session_id"] != sessionID {
		t.Fatalf("public consent view: %d %v", code, view)
	}

	// The notification is visible to the tenant's outbox and can be marked sent.
	code, list := call(http.MethodGet, "/api/notifications", nil)
	if code != http.StatusOK {
		t.Fatalf("list notifications: %d %v", code, list)
	}
	code, sent := call(http.MethodPost, "/api/notifications/"+notifID+"/sent", map[string]any{})
	if code != http.StatusOK || sent["status"] != "sent" {
		t.Fatalf("mark sent: %d %v", code, sent)
	}

	// An unknown consent token is 404 and never resolves another tenant's
	// session.
	if code, _ := public(http.MethodGet, "/api/public/consent/not-a-token"); code != http.StatusNotFound {
		t.Fatalf("unknown token = %d, want 404", code)
	}
}
