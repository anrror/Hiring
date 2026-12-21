package domain

import (
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anrror/Hiring/go/internal/platform/ddd"
	"github.com/anrror/Hiring/go/internal/platform/idgen"
)

// TranscriptStatus is the lifecycle of a stored transcript. Only a final
// transcript may be used for evidence review; a draft may be kept for interim
// display but never verified against.
type TranscriptStatus string

const (
	TranscriptDraft TranscriptStatus = "draft"
	TranscriptFinal TranscriptStatus = "final"
)

// Transcript errors.
var (
	ErrTranscriptInvalid    = errors.New("transcript: invalid input")
	ErrTranscriptConsent    = errors.New("transcript: candidate has not consented to transcription")
	ErrTranscriptNotFound   = errors.New("transcript: not found")
	ErrTranscriptSegmentErr = errors.New("transcript: invalid segment")
)

// TranscriptSegment is one timed utterance in a transcript.
type TranscriptSegment struct {
	Seq        int
	Speaker    string
	Channel    string
	StartMs    int
	EndMs      int
	Text       string
	Confidence float64
}

// Transcript is the aggregate root for a versioned transcript of one
// interview session. Transcripts are derived from candidate speech, so a
// transcript can only exist when the session's consent allows transcription,
// and its text must never be copied into audit or event payloads.
type Transcript struct {
	ddd.Aggregate
	id        string
	tenantID  string
	sessionID string
	// number is the 1-based version within a session; every transcription run
	// produces a new version and the latest one is used for evidence review.
	number    int
	provider  string
	status    TranscriptStatus
	segments  []TranscriptSegment
	createdAt time.Time
}

// NewTranscript validates and creates a transcript. Segments are ordered by
// Seq (stable sort) and must have non-empty text within length bounds.
func NewTranscript(tenantID, sessionID, provider string, number int, segments []TranscriptSegment, now time.Time) (*Transcript, error) {
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(sessionID) == "" {
		return nil, errors.New("transcript: tenant and session are required")
	}
	if number < 1 {
		return nil, errors.New("transcript: version must be >= 1")
	}
	if strings.TrimSpace(provider) == "" {
		provider = "manual"
	}
	if utf8.RuneCountInString(provider) > 64 {
		return nil, errors.New("transcript: provider name too long")
	}
	if len(segments) == 0 {
		return nil, errors.New("transcript: at least one segment is required")
	}
	if len(segments) > 10000 {
		return nil, errors.New("transcript: too many segments")
	}
	clean := make([]TranscriptSegment, len(segments))
	for i, seg := range segments {
		text := strings.TrimSpace(seg.Text)
		if text == "" {
			return nil, ErrTranscriptSegmentErr
		}
		if utf8.RuneCountInString(text) > 10000 {
			return nil, ErrTranscriptSegmentErr
		}
		if seg.StartMs < 0 || seg.EndMs < seg.StartMs {
			return nil, ErrTranscriptSegmentErr
		}
		if seg.Confidence < 0 || seg.Confidence > 1 {
			return nil, ErrTranscriptSegmentErr
		}
		clean[i] = TranscriptSegment{
			Seq: i, Speaker: defaultString(seg.Speaker, "unknown"), Channel: defaultString(seg.Channel, "unknown"),
			StartMs: seg.StartMs, EndMs: seg.EndMs, Text: text, Confidence: seg.Confidence,
		}
	}
	t := &Transcript{
		Aggregate: ddd.NewAggregate(), id: idgen.New("tr"), tenantID: tenantID, sessionID: sessionID,
		number: number, provider: strings.TrimSpace(provider), status: TranscriptFinal,
		segments: clean, createdAt: now,
	}
	t.Raise("interview.transcript_added", now, map[string]any{
		"session_id": sessionID, "transcript_id": t.id, "version": number, "segments": len(clean),
	})
	return t, nil
}

func defaultString(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return strings.TrimSpace(v)
}

// RehydrateTranscript restores a transcript without emitting events.
func RehydrateTranscript(id, tenantID, sessionID string, number int, provider string, status TranscriptStatus, segments []TranscriptSegment, version int, createdAt time.Time) *Transcript {
	t := &Transcript{
		Aggregate: ddd.NewAggregate(), id: id, tenantID: tenantID, sessionID: sessionID, number: number,
		provider: provider, status: status, segments: append([]TranscriptSegment(nil), segments...), createdAt: createdAt,
	}
	t.Restore(version)
	return t
}

func (t *Transcript) ID() string               { return t.id }
func (t *Transcript) TenantID() string         { return t.tenantID }
func (t *Transcript) SessionID() string        { return t.sessionID }
func (t *Transcript) Number() int              { return t.number }
func (t *Transcript) Provider() string         { return t.provider }
func (t *Transcript) Status() TranscriptStatus { return t.status }
func (t *Transcript) CreatedAt() time.Time     { return t.createdAt }
func (t *Transcript) Segments() []TranscriptSegment {
	return append([]TranscriptSegment(nil), t.segments...)
}

// Text joins the segment texts in order. It is the text AI evidence quotes are
// verified against, so it must not be altered after the transcript is final.
func (t *Transcript) Text() string {
	parts := make([]string, len(t.segments))
	for i, seg := range t.segments {
		parts[i] = seg.Text
	}
	return strings.Join(parts, "\n")
}

// Final reports whether this transcript can be used as the evidence source.
func (t *Transcript) Final() bool { return t.status == TranscriptFinal }
