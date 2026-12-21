package application

import (
	"context"
	"testing"
	"time"

	domain "github.com/anrror/Hiring/go/internal/audit/domain"
	"github.com/anrror/Hiring/go/internal/platform/clock"
)

// A tenant with more entries than the requested limit must still verify the
// windowed chain: trimming the oldest rows must not be reported as tampering.
func TestWindowedAuditListStillVerifies(t *testing.T) {
	svc := NewService(NewMemoryRepo(), clock.Fixed{T: time.Unix(1000, 0)})
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		if err := svc.Record(ctx, "tnt_a", domain.ActorUser, "u1", "action", "e", "1", map[string]any{"i": i}); err != nil {
			t.Fatal(err)
		}
	}
	admin := ctxFor("a", "tnt_a", "admin")
	rows, err := svc.List(admin, 2)
	if err != nil {
		t.Fatalf("windowed list failed: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rows))
	}
	if rows[1].PrevHash != rows[0].Hash {
		t.Fatal("window is not internally chained")
	}
}
