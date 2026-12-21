package postgres

import (
	"context"
	"encoding/json"
	"time"

	"github.com/anrror/Hiring/go/internal/interview/domain"
	"github.com/anrror/Hiring/go/internal/platform/postgres"
)

// TranscriptRepo stores transcripts on PostgreSQL with RLS. Segments are stored
// as a JSONB array on the transcript row: they are always read and written as
// a whole (there is no segment-level query or update), and keeping them in one
// row makes the transcript write atomic with its version.
type TranscriptRepo struct{ db *postgres.DB }

func NewTranscriptRepo(db *postgres.DB) *TranscriptRepo { return &TranscriptRepo{db: db} }

type transcriptSegmentJSON struct {
	Seq        int     `json:"seq"`
	Speaker    string  `json:"speaker"`
	Channel    string  `json:"channel,omitempty"`
	StartMs    int     `json:"start_ms"`
	EndMs      int     `json:"end_ms"`
	Text       string  `json:"text"`
	Confidence float64 `json:"confidence,omitempty"`
}

func (r *TranscriptRepo) NextNumber(ctx context.Context, tenantID, sessionID string) (int, error) {
	next := 1
	err := r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q postgres.Querier) error {
		// Lock the interview row so concurrent transcript creation for the same
		// session cannot pick the same version number (two transactions reading
		// MAX before either inserts would both choose the same number). The lock
		// is held in the caller's transaction and released at commit. A session
		// outside the tenant is invisible under RLS (no rows), reported as not
		// found rather than silently starting at version 1.
		var lockedID string
		err := q.QueryRow(ctx, `SELECT id FROM interview_sessions WHERE id=$1 AND tenant_id=$2 FOR UPDATE`, sessionID, tenantID).Scan(&lockedID)
		if postgres.IsNoRows(err) {
			return domain.ErrTranscriptNotFound
		}
		if err != nil {
			return err
		}
		var maxNumber int
		if err := q.QueryRow(ctx, `SELECT COALESCE(MAX(number), 0) FROM transcripts WHERE tenant_id=$1 AND session_id=$2`, tenantID, sessionID).Scan(&maxNumber); err != nil {
			return err
		}
		next = maxNumber + 1
		return nil
	})
	if err != nil {
		return 0, err
	}
	return next, nil
}

func (r *TranscriptRepo) Save(ctx context.Context, tenantID string, t *domain.Transcript) error {
	if t == nil || t.TenantID() != tenantID {
		return domain.ErrTranscriptInvalid
	}
	segs := make([]transcriptSegmentJSON, len(t.Segments()))
	for i, s := range t.Segments() {
		segs[i] = transcriptSegmentJSON{Seq: s.Seq, Speaker: s.Speaker, Channel: s.Channel, StartMs: s.StartMs, EndMs: s.EndMs, Text: s.Text, Confidence: s.Confidence}
	}
	raw, err := json.Marshal(segs)
	if err != nil {
		return err
	}
	return r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q postgres.Querier) error {
		if t.BaseVersion() <= 1 {
			_, err := q.Exec(ctx, `INSERT INTO transcripts (id, tenant_id, session_id, number, provider, status, segments, version, created_at)
				VALUES ($1,$2,$3,$4,$5,$6,$7::jsonb,$8,$9)`, t.ID(), tenantID, t.SessionID(), t.Number(), t.Provider(), string(t.Status()), string(raw), t.Version(), t.CreatedAt())
			return err
		}
		// Transcripts are immutable after creation in this version: an update
		// would invalidate every evidence quote verified against the old text.
		return domain.ErrVersionConflict
	})
}

func (r *TranscriptRepo) LatestBySession(ctx context.Context, tenantID, sessionID string) (*domain.Transcript, error) {
	var out *domain.Transcript
	err := r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q postgres.Querier) error {
		var id string
		var number, version int
		var provider, status string
		var raw []byte
		var createdAt time.Time
		err := q.QueryRow(ctx, `SELECT id, number, provider, status, segments, version, created_at FROM transcripts
			WHERE tenant_id=$1 AND session_id=$2 ORDER BY number DESC LIMIT 1`, tenantID, sessionID).Scan(
			&id, &number, &provider, &status, &raw, &version, &createdAt)
		if postgres.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		var segs []transcriptSegmentJSON
		if err := json.Unmarshal(raw, &segs); err != nil {
			return err
		}
		out = domain.RehydrateTranscript(id, tenantID, sessionID, number, provider, domain.TranscriptStatus(status), toSegments(segs), version, createdAt)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		return nil, domain.ErrTranscriptNotFound
	}
	return out, nil
}

// DeleteBySession removes every transcript version of the session. The RLS
// policy limits the delete to the tenant's own rows.
func (r *TranscriptRepo) DeleteBySession(ctx context.Context, tenantID, sessionID string) (int, error) {
	removed := 0
	err := r.db.WithTenant(ctx, tenantID, func(ctx context.Context, q postgres.Querier) error {
		tag, err := q.Exec(ctx, `DELETE FROM transcripts WHERE tenant_id=$1 AND session_id=$2`, tenantID, sessionID)
		if err != nil {
			return err
		}
		removed = int(tag.RowsAffected())
		return nil
	})
	if err != nil {
		return 0, err
	}
	return removed, nil
}

func toSegments(in []transcriptSegmentJSON) []domain.TranscriptSegment {
	out := make([]domain.TranscriptSegment, len(in))
	for i, s := range in {
		out[i] = domain.TranscriptSegment{Seq: s.Seq, Speaker: s.Speaker, Channel: s.Channel, StartMs: s.StartMs, EndMs: s.EndMs, Text: s.Text, Confidence: s.Confidence}
	}
	return out
}

var _ domain.TranscriptRepository = (*TranscriptRepo)(nil)
