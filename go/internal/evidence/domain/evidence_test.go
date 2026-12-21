package domain

import (
	"errors"
	"strings"
	"testing"
	"time"
)

var t0 = time.Unix(1000, 0)

func newDraft(t *testing.T) *Evaluation {
	t.Helper()
	e, err := CreateDraft("tnt_a", "int_1", "rub_1", 1, []string{"c1", "c2"}, t0)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestDraftStartsUnreviewed(t *testing.T) {
	e := newDraft(t)
	if e.Status() != EvalDraft {
		t.Fatalf("status = %s", e.Status())
	}
	if err := e.Submit("u1", "", t0); !errors.Is(err, ErrUnreviewedItems) {
		t.Fatalf("err = %v, want ErrUnreviewedItems", err)
	}
}

func TestAttachAIDraftDoesNotSetFinalScore(t *testing.T) {
	e := newDraft(t)
	if err := e.AttachAIDraft("c1", "good", 4, nil, t0); err != nil {
		t.Fatal(err)
	}
	items := e.Items()
	if items[0].Score != 0 || items[0].Reviewed {
		t.Fatal("AI draft must not set final score or mark reviewed")
	}
}

func TestReviewThenSubmit(t *testing.T) {
	e := newDraft(t)
	if err := e.ReviewItem("c1", 4, "solid", nil, "u1", t0); err != nil {
		t.Fatal(err)
	}
	if err := e.Submit("u1", "", t0); !errors.Is(err, ErrUnreviewedItems) {
		t.Fatalf("err = %v, want ErrUnreviewedItems", err)
	}
	if err := e.ReviewItem("c2", 3, "", nil, "u1", t0); err != nil {
		t.Fatal(err)
	}
	if err := e.Submit("u1", "ok", t0); err != nil {
		t.Fatal(err)
	}
	if e.Status() != EvalSubmitted {
		t.Fatalf("status = %s", e.Status())
	}
	if err := e.ReviewItem("c1", 5, "", nil, "u1", t0); !errors.Is(err, ErrAlreadySubmitted) {
		t.Fatalf("err = %v, want ErrAlreadySubmitted", err)
	}
}

func TestScoreBoundsAndUnknownCompetency(t *testing.T) {
	e := newDraft(t)
	if err := e.ReviewItem("c1", 0, "", nil, "u1", t0); err == nil {
		t.Fatal("score 0 must be rejected")
	}
	if err := e.ReviewItem("c1", 6, "", nil, "u1", t0); err == nil {
		t.Fatal("score 6 must be rejected")
	}
	if err := e.ReviewItem("nope", 3, "", nil, "u1", t0); err == nil {
		t.Fatal("unknown competency must be rejected")
	}
}

func TestQuoteMustBeVerbatim(t *testing.T) {
	e := newDraft(t)
	transcript := "candidate: I led the payments migration using Go."
	if err := e.EnsureQuoteVerbatim("I led the payments migration", transcript); err != nil {
		t.Fatalf("verbatim quote rejected: %v", err)
	}
	if err := e.EnsureQuoteVerbatim("I led the hiring platform", transcript); !errors.Is(err, ErrEvidenceMismatch) {
		t.Fatalf("err = %v, want ErrEvidenceMismatch", err)
	}
	// Case/whitespace mutations must not pass as verbatim.
	if err := e.EnsureQuoteVerbatim("i led the payments migration", transcript); err == nil {
		t.Fatal("lowercased quote must not match")
	}
}

func TestLongCommentRejected(t *testing.T) {
	if err := ValidateCommentBounds(strings.Repeat("x", 5000)); err == nil {
		t.Fatal("expected long comment to fail")
	}
}
