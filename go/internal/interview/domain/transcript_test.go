package domain

import (
	"errors"
	"testing"
	"time"
)

func TestNewTranscriptValidatesSegments(t *testing.T) {
	now := time.Unix(1000, 0)
	segs := []TranscriptSegment{
		{Speaker: "candidate", StartMs: 0, EndMs: 1000, Text: "first answer"},
		{Speaker: "interviewer", StartMs: 1000, EndMs: 2000, Text: "follow-up question"},
	}
	tr, err := NewTranscript("tnt_a", "int_1", "mock", 1, segs, now)
	if err != nil {
		t.Fatal(err)
	}
	if tr.Number() != 1 || tr.Status() != TranscriptFinal || tr.Provider() != "mock" {
		t.Fatalf("transcript = %+v", tr)
	}
	got := tr.Segments()
	if len(got) != 2 || got[0].Seq != 0 || got[1].Seq != 1 {
		t.Fatalf("segments not ordered/sequenced: %+v", got)
	}
	if tr.Text() != "first answer\nfollow-up question" {
		t.Fatalf("text = %q", tr.Text())
	}
	// Empty text, negative timing and bad confidence are rejected.
	bad := []TranscriptSegment{{Text: "   "}}
	if _, err := NewTranscript("tnt_a", "int_1", "mock", 1, bad, now); !errors.Is(err, ErrTranscriptSegmentErr) {
		t.Fatalf("empty text err = %v", err)
	}
	bad = []TranscriptSegment{{Text: "x", StartMs: 100, EndMs: 50}}
	if _, err := NewTranscript("tnt_a", "int_1", "mock", 1, bad, now); !errors.Is(err, ErrTranscriptSegmentErr) {
		t.Fatalf("bad timing err = %v", err)
	}
	bad = []TranscriptSegment{{Text: "x", Confidence: 2}}
	if _, err := NewTranscript("tnt_a", "int_1", "mock", 1, bad, now); !errors.Is(err, ErrTranscriptSegmentErr) {
		t.Fatalf("bad confidence err = %v", err)
	}
	if _, err := NewTranscript("", "int_1", "mock", 1, segs, now); err == nil {
		t.Fatal("missing tenant accepted")
	}
	if _, err := NewTranscript("tnt_a", "", "mock", 1, segs, now); err == nil {
		t.Fatal("missing session accepted")
	}
	if _, err := NewTranscript("tnt_a", "int_1", "mock", 0, segs, now); err == nil {
		t.Fatal("version 0 accepted")
	}
}
