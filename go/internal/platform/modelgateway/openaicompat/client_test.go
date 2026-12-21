package openaicompat

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/anrror/Hiring/go/internal/platform/modelgateway"
)

func TestNewRejectsMissingConfiguration(t *testing.T) {
	for _, cfg := range []Config{
		{APIKey: "k", Model: "m"},
		{BaseURL: "http://x", Model: "m"},
		{BaseURL: "http://x", APIKey: "k"},
		{BaseURL: "http://x", APIKey: "k", Model: "m", Temperature: 3},
		{BaseURL: "http://x", APIKey: "k", Model: "m", MaxTokens: -1},
	} {
		if _, err := New(cfg); !errors.Is(err, modelgateway.ErrInvalidConfig) {
			t.Errorf("config %+v accepted: %v", cfg, err)
		}
	}
}

func TestCompleteCallsChatCompletionsWithAuth(t *testing.T) {
	var gotAuth, gotPath string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"summary\":\"ok\"}"}}],"usage":{"prompt_tokens":11,"completion_tokens":7}}`))
	}))
	defer srv.Close()
	client, err := New(Config{BaseURL: srv.URL + "/v1", APIKey: "test-key", Model: "model-a", Temperature: 0.2, MaxTokens: 500})
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Complete(context.Background(), modelgateway.Request{
		Kind: "screening_agent", JSONMode: true,
		Messages: []modelgateway.Message{{Role: "system", Content: "s"}, {Role: "user", Content: "u"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/v1/chat/completions" || gotAuth != "Bearer test-key" {
		t.Fatalf("path=%q auth=%q", gotPath, gotAuth)
	}
	if gotBody["model"] != "model-a" || gotBody["temperature"] != 0.2 || gotBody["max_tokens"] != float64(500) {
		t.Fatalf("body = %+v", gotBody)
	}
	if rf, ok := gotBody["response_format"].(map[string]any); !ok || rf["type"] != "json_object" {
		t.Fatalf("response_format = %+v", gotBody["response_format"])
	}
	if resp.Content != `{"summary":"ok"}` || resp.Usage.PromptTokens != 11 || resp.Usage.CompletionTokens != 7 {
		t.Fatalf("response = %+v", resp)
	}
	if resp.Provider != "openai-compatible" || resp.Model != "model-a" {
		t.Fatalf("provider/model = %q/%q", resp.Provider, resp.Model)
	}
}

func TestCompleteRoutesKindToRoleModel(t *testing.T) {
	var gotModel string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotModel, _ = body["model"].(string)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{}"}}]}`))
	}))
	defer srv.Close()
	client, err := New(Config{BaseURL: srv.URL, APIKey: "k", Model: "default", RoleModels: map[string]string{"review_agent": "evidence-model"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Complete(context.Background(), modelgateway.Request{Kind: "review_agent", JSONMode: true, Messages: []modelgateway.Message{{Role: "user", Content: "x"}}}); err != nil {
		t.Fatal(err)
	}
	if gotModel != "evidence-model" {
		t.Fatalf("model = %q", gotModel)
	}
	// Unknown kind falls back to the base model.
	if _, err := client.Complete(context.Background(), modelgateway.Request{Kind: "copilot", JSONMode: true, Messages: []modelgateway.Message{{Role: "user", Content: "x"}}}); err != nil {
		t.Fatal(err)
	}
	if gotModel != "default" {
		t.Fatalf("fallback model = %q", gotModel)
	}
}

func TestCompleteRetriesOnceWithoutJSONModeOnUnsupportedGateway(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if _, ok := body["response_format"]; ok {
			atomic.AddInt32(&calls, 1)
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"response_format not supported"}}`))
			return
		}
		atomic.AddInt32(&calls, 1)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{}"}}]}`))
	}))
	defer srv.Close()
	client, _ := New(Config{BaseURL: srv.URL, APIKey: "k", Model: "m"})
	if _, err := client.Complete(context.Background(), modelgateway.Request{JSONMode: true, Messages: []modelgateway.Message{{Role: "user", Content: "x"}}}); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2 (json mode then retry)", calls)
	}
}

func TestCompleteDoesNotRetryAuthFailures(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	client, _ := New(Config{BaseURL: srv.URL, APIKey: "k", Model: "m"})
	_, err := client.Complete(context.Background(), modelgateway.Request{JSONMode: true, Messages: []modelgateway.Message{{Role: "user", Content: "x"}}})
	if !errors.Is(err, modelgateway.ErrUpstream) {
		t.Fatalf("err = %v", err)
	}
	if calls != 1 {
		t.Fatalf("auth failure retried: calls = %d", calls)
	}
}

func TestCompleteRejectsEmptyAndBadResponses(t *testing.T) {
	for _, body := range []string{
		`{"choices":[]}`,
		`{"choices":[{"message":{"content":""}}]}`,
		`not json`,
		`{"choices":[{"message":{"content":"x"}}],"usage":{"prompt_tokens":-1}}`,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(body))
		}))
		client, _ := New(Config{BaseURL: srv.URL, APIKey: "k", Model: "m"})
		if _, err := client.Complete(context.Background(), modelgateway.Request{Messages: []modelgateway.Message{{Role: "user", Content: "x"}}}); err == nil {
			t.Errorf("bad body accepted: %s", body)
		}
		srv.Close()
	}
}

func TestErrorDoesNotLeakAPIKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	client, _ := New(Config{BaseURL: srv.URL, APIKey: "super-secret-key-value", Model: "m"})
	_, err := client.Complete(context.Background(), modelgateway.Request{Messages: []modelgateway.Message{{Role: "user", Content: "x"}}})
	if err == nil {
		t.Fatal("expected error")
	}
	if errors.Is(err, modelgateway.ErrNotConfigured) {
		t.Fatal("configured gateway reported not configured")
	}
	if contains(err.Error(), "super-secret-key-value") {
		t.Fatalf("error leaks API key: %v", err)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
