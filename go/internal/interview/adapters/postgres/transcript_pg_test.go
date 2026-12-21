//go:build pgtest

package postgres

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/anrror/Hiring/go/internal/interview/domain"
	pgadapter "github.com/anrror/Hiring/go/internal/platform/postgres"
)

const (
	transcriptAppDSN = "postgres://ios_app:app_pw@127.0.0.1:55432/interviewos?sslmode=disable"
	transcriptMigDSN = "postgres://ios_migrator:mig_pw@127.0.0.1:55432/interviewos?sslmode=disable"
)

// TestTranscriptRepoPostgres verifies versioning, cross-tenant isolation and
// cascade deletion on real PostgreSQL.
func TestTranscriptRepoPostgres(t *testing.T) {
	ctx := context.Background()
	files, err := filepath.Glob("../../../../migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := pgadapter.Migrate(ctx, transcriptMigDSN, files...); err != nil {
		t.Fatal(err)
	}
	app, err := pgadapter.Open(ctx, transcriptAppDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	owner, err := pgadapter.Open(ctx, transcriptMigDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	const tenant = "tnt_transcript_pg"
	if err := owner.WithTenant(ctx, tenant, func(ctx context.Context, q pgadapter.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO tenants (id, slug, name, status, isolation, region) VALUES ($1,$1,$1,'active','pooled','cn-east') ON CONFLICT (id) DO NOTHING`, tenant)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	const sessionID = "int_transcript_pg"
	if err := owner.WithTenant(ctx, tenant, func(ctx context.Context, q pgadapter.Querier) error {
		_, err := q.Exec(ctx, `INSERT INTO interview_sessions (id, tenant_id, title, candidate_id, interviewer, status)
			VALUES ($1,$2,'T','c1','i1','created') ON CONFLICT (id) DO NOTHING`, sessionID, tenant)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	repo := NewTranscriptRepo(app)
	// Clean any previous run for this session.
	if _, err := repo.DeleteBySession(ctx, tenant, sessionID); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	tr1, err := domain.NewTranscript(tenant, sessionID, "mock", 1, []domain.TranscriptSegment{
		{Speaker: "candidate", StartMs: 0, EndMs: 1000, Text: "first version speech"},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, tenant, tr1); err != nil {
		t.Fatalf("save v1: %v", err)
	}
	// Second version: number must increment (NextNumber). The unique
	// (session_id, number) constraint also protects against duplicates.
	next, err := repo.NextNumber(ctx, tenant, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if next != 2 {
		t.Fatalf("next number = %d, want 2", next)
	}
	tr2, err := domain.NewTranscript(tenant, sessionID, "mock", next, []domain.TranscriptSegment{
		{Speaker: "candidate", StartMs: 0, EndMs: 1500, Text: "second version speech"},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, tenant, tr2); err != nil {
		t.Fatalf("save v2: %v", err)
	}
	latest, err := repo.LatestBySession(ctx, tenant, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if latest.Number() != 2 || latest.Text() != "second version speech" {
		t.Fatalf("latest = number %d text %q", latest.Number(), latest.Text())
	}
	if len(latest.Segments()) != 1 || latest.Segments()[0].EndMs != 1500 {
		t.Fatalf("segments not round-tripped: %+v", latest.Segments())
	}
	// Cross-tenant read must be not found (RLS).
	if _, err := repo.LatestBySession(ctx, "tnt_transcript_other", sessionID); !errors.Is(err, domain.ErrTranscriptNotFound) {
		t.Fatalf("cross-tenant transcript read err = %v", err)
	}
	// A transcript for another tenant's session cannot be stored by this tenant;
	// RLS rejects the foreign session reference (or the FK does).
	foreign, err := domain.NewTranscript("tnt_transcript_other", sessionID, "mock", 3, []domain.TranscriptSegment{{Text: "x"}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, "tnt_transcript_other", foreign); err == nil {
		t.Fatal("stored a transcript under another tenant's session")
	}
	// Deleting the session's transcripts removes all versions for this tenant.
	removed, err := repo.DeleteBySession(ctx, tenant, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if removed != 2 {
		t.Fatalf("removed = %d, want 2", removed)
	}
	if _, err := repo.LatestBySession(ctx, tenant, sessionID); !errors.Is(err, domain.ErrTranscriptNotFound) {
		t.Fatalf("transcript survived delete: %v", err)
	}
	// NextNumber resets to 1 after all versions are deleted.
	next, err = repo.NextNumber(ctx, tenant, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	if next != 1 {
		t.Fatalf("next number after delete = %d, want 1", next)
	}
}
