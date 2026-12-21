package domain

import (
	"errors"
	"testing"
	"time"
)

var t0 = time.Unix(1000, 0)

func TestJobLifecycle(t *testing.T) {
	j, err := NewJob("tnt_a", "Backend", "Eng", "Shanghai", 2, "JD text", []string{"Go"}, "rub_1", "u1", t0)
	if err != nil {
		t.Fatal(err)
	}
	if j.Status() != JobDraft {
		t.Fatalf("status = %s", j.Status())
	}
	if err := j.Publish(t0); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("draft publish err = %v", err)
	}
	if err := j.SubmitForApproval(t0); err != nil {
		t.Fatal(err)
	}
	if err := j.Approve("u2", t0); err != nil {
		t.Fatal(err)
	}
	if err := j.Publish(t0); err != nil {
		t.Fatal(err)
	}
	if j.Status() != JobRecruiting {
		t.Fatalf("status = %s", j.Status())
	}
	if err := j.Pause(t0); err != nil {
		t.Fatal(err)
	}
	if err := j.Resume(t0); err != nil {
		t.Fatal(err)
	}
	if err := j.Close(t0); err != nil {
		t.Fatal(err)
	}
	if err := j.Publish(t0); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("closed publish err = %v", err)
	}
}

func TestPublishRequiresRubricAndJD(t *testing.T) {
	j, _ := NewJob("tnt_a", "Backend", "", "", 1, "", nil, "", "u1", t0)
	_ = j.SubmitForApproval(t0)
	_ = j.Approve("u2", t0)
	if err := j.Publish(t0); !errors.Is(err, ErrNotEligible) {
		t.Fatalf("err = %v, want ErrNotEligible", err)
	}
}

func TestApplicationStageGraph(t *testing.T) {
	a, err := NewApplication("tnt_a", "job_1", "cand_1", "careers", t0)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.MoveTo(StageOffer, t0); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("new->offer err = %v", err)
	}
	if err := a.MoveTo(StageScreening, t0); err != nil {
		t.Fatal(err)
	}
	if err := a.MoveTo(StageInterview, t0); err != nil {
		t.Fatal(err)
	}
	if err := a.MoveToOffer(t0); err != nil {
		t.Fatal(err)
	}
	if err := a.Hire(t0); err != nil {
		t.Fatal(err)
	}
	if err := a.MoveTo(StageRejected, t0); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("hired->rejected err = %v", err)
	}
}

func TestOfferWorkflow(t *testing.T) {
	o, err := NewOffer("tnt_a", "app_1", "u1", 5000000, 2, "0.1%", "2025-01-01", t0)
	if err != nil {
		t.Fatal(err)
	}
	if err := o.Send(t0); !errors.Is(err, ErrOfferInvalidTransition) {
		t.Fatalf("draft send err = %v", err)
	}
	if err := o.Submit("u1", t0); err != nil {
		t.Fatal(err)
	}
	if err := o.Approve("u1", t0); !errors.Is(err, ErrNotEligible) {
		t.Fatalf("self-approval err = %v, want ErrNotEligible", err)
	}
	if err := o.Approve("u2", t0); err != nil {
		t.Fatal(err)
	}
	if err := o.Send(t0); err != nil {
		t.Fatal(err)
	}
	if err := o.Accept(t0); err != nil {
		t.Fatal(err)
	}
	if err := o.Decline(t0); !errors.Is(err, ErrOfferInvalidTransition) {
		t.Fatalf("decline after accept err = %v", err)
	}
}

func TestOfferNotEditableAfterSubmit(t *testing.T) {
	o, _ := NewOffer("tnt_a", "app_1", "u1", 5000000, 1, "", "", t0)
	_ = o.Submit("u1", t0)
	if err := o.Update(6000000, 1, "", "", t0); !errors.Is(err, ErrOfferNotEditable) {
		t.Fatalf("err = %v, want ErrOfferNotEditable", err)
	}
}

func TestOfferAmountBounds(t *testing.T) {
	if _, err := NewOffer("tnt_a", "app_1", "u1", 0, 1, "", "", t0); err == nil {
		t.Fatal("expected zero salary to fail")
	}
	if _, err := NewOffer("tnt_a", "app_1", "u1", 100, 13, "", "", t0); err == nil {
		t.Fatal("expected bonus > 12 to fail")
	}
}
