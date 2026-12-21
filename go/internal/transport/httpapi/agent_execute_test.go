package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/anrror/Hiring/go/internal/platform/modelgateway/openaicompat"
)

// TestAgentExecuteRouteWithoutGatewayIs503 verifies no fabricated model output:
// executing a run without a configured provider returns an explicit 503.
func TestAgentExecuteRouteWithoutGatewayIs503(t *testing.T) {
	h := newHarness(t)
	admin := h.login("admin@example.com", "tnt_a")
	w, run := h.call(http.MethodPost, "/api/agent-runs", admin, map[string]any{
		"kind": "job_intake", "input_ref": "job:job_1", "needs_approval": true,
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("start run: %d %s", w.Code, w.Body.String())
	}
	id, _ := run["id"].(string)
	execW, body := h.call(http.MethodPost, "/api/agent-runs/"+id+"/execute", admin, map[string]any{})
	if execW.Code != http.StatusServiceUnavailable {
		t.Fatalf("execute without gateway = %d %s, want 503", execW.Code, execW.Body.String())
	}
	errObj, _ := body["error"].(map[string]any)
	if errObj == nil || errObj["code"] != "MODEL_NOT_CONFIGURED" {
		t.Fatalf("error body = %s", execW.Body.String())
	}
}

// TestAgentExecuteRouteWithGateway verifies the HTTP route drives the model
// gateway and the run leaves human approval pending.
func TestAgentExecuteRouteWithGateway(t *testing.T) {
	h := newHarness(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"summary\":\"draft\"}"}}],"usage":{"prompt_tokens":5,"completion_tokens":6}}`))
	}))
	defer srv.Close()
	gw, err := openaicompat.New(openaicompat.Config{BaseURL: srv.URL, APIKey: "test-key", Model: "fake"})
	if err != nil {
		t.Fatal(err)
	}
	h.sys.WithModelGateway(gw)

	admin := h.login("admin@example.com", "tnt_a")
	w, run := h.call(http.MethodPost, "/api/agent-runs", admin, map[string]any{
		"kind": "screening_agent", "input_ref": "application:app_1", "needs_approval": true,
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("start run: %d %s", w.Code, w.Body.String())
	}
	id, _ := run["id"].(string)
	execW, out := h.call(http.MethodPost, "/api/agent-runs/"+id+"/execute", admin, map[string]any{})
	if execW.Code != http.StatusOK {
		t.Fatalf("execute = %d %s", execW.Code, execW.Body.String())
	}
	if out["status"] != "completed" {
		t.Fatalf("status = %v", out["status"])
	}
	// Approval is still human-only and creator cannot self-approve.
	if apW, _ := h.call(http.MethodPost, "/api/agent-runs/"+id+"/approve", admin, map[string]any{}); apW.Code == http.StatusOK {
		t.Fatalf("creator self-approved: %d", apW.Code)
	}
}
