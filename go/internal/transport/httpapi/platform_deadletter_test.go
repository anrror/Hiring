package httpapi

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/anrror/Hiring/go/internal/platform/events"
)

// TestPlatformDeadLettersOverHTTP verifies the operator can list in-memory
// dead letters, that payloads are not exposed, that requeue makes the row
// deliverable again, and that the routes require a platform session.
func TestPlatformDeadLettersOverHTTP(t *testing.T) {
	h, pid := platformHarness(t)
	// Exhaust the retry budget with a failing consumer.
	sys := h.sys
	sys.Outbox.WithWorker("http-dl", time.Minute, 1)
	// Replace delivery with a failing one by publishing through the publisher.
	// The in-memory bus has no failing subscriber, so mark a row as a dead
	// letter directly through the publisher's store.
	if err := sys.Outbox.Publish(context.Background(), events.Envelope{
		TenantID: "tnt_a", Name: "dead.letter.test", Payload: map[string]any{"candidate": "secret-name"},
	}); err != nil {
		t.Fatal(err)
	}
	// Drain publishes it (no subscribers fail), so nothing is dead yet.
	_ = sys.Outbox.Drain(context.Background(), 10)
	rows, err := sys.OutboxStore.DeadLetters(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("unexpected dead letters: %+v", rows)
	}

	// A failing downstream consumer: the retry budget is 1, so this event
	// becomes a dead letter on its first failed delivery.
	sys.Bus.Subscribe("dead.consumer", func(context.Context, events.Envelope) error {
		return errors.New("consumer down")
	})
	if err := sys.Outbox.Publish(context.Background(), events.Envelope{
		TenantID: "tnt_a", Name: "dead.consumer", Payload: map[string]any{"candidate": "secret-name"},
	}); err != nil {
		t.Fatal(err)
	}
	// The in-process publisher auto-drains; the failing consumer triggers the
	// retry budget (1) and dead-letters the row.
	rows, err = sys.OutboxStore.DeadLetters(context.Background(), 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("dead letters after failure = %d, %v", len(rows), err)
	}
	deadID := rows[0].ID

	// Unauthenticated access is rejected.
	if w, _ := h.platformCall(http.MethodGet, "/api/platform/dead-letters", "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated dead letters = %d", w.Code)
	}
	// Authenticated list works (empty).
	w, body := h.platformCall(http.MethodGet, "/api/platform/dead-letters", pid, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("dead letters = %d %s", w.Code, w.Body.String())
	}
	list, _ := body["dead_letters"].([]any)
	if len(list) != 1 {
		t.Fatalf("dead letters list = %v", body)
	}
	entry, _ := list[0].(map[string]any)
	if entry["id"] != deadID || entry["tenant_id"] != "tnt_a" || entry["name"] != "dead.consumer" {
		t.Fatalf("dead letter entry = %v", entry)
	}
	// The payload (which can contain candidate-derived data) must not be exposed.
	if _, leaked := entry["payload"]; leaked {
		t.Fatalf("payload exposed in dead letter list: %v", entry)
	}
	// Requeue is permitted for the operator; the row becomes pending again.
	if wq, _ := h.platformCall(http.MethodPost, "/api/platform/dead-letters/"+deadID+"/requeue", pid, map[string]any{}); wq.Code != http.StatusOK {
		t.Fatalf("requeue = %d %s", wq.Code, wq.Body.String())
	}
	if rows, _ := sys.OutboxStore.DeadLetters(context.Background(), 10); len(rows) != 0 {
		t.Fatalf("row still dead after requeue: %d", len(rows))
	}
	// A tenant session cookie is not a platform session.
	tenantAdmin := h.login("admin@example.com", "tnt_a")
	if w2, _ := h.platformCall(http.MethodGet, "/api/platform/dead-letters", tenantAdmin, nil); w2.Code != http.StatusUnauthorized {
		t.Fatalf("tenant session reached platform dead letters: %d", w2.Code)
	}
	// Unknown action is 404.
	if w3, _ := h.platformCall(http.MethodPost, "/api/platform/dead-letters/x/retry", pid, map[string]any{}); w3.Code != http.StatusNotFound {
		t.Fatalf("unknown action = %d", w3.Code)
	}
	// Requeue of a non-existent row is a conflict (the store reports not found).
	if w4, _ := h.platformCall(http.MethodPost, "/api/platform/dead-letters/nope/requeue", pid, map[string]any{}); w4.Code != http.StatusConflict {
		t.Fatalf("requeue unknown = %d", w4.Code)
	}
}
