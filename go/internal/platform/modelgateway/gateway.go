// Package modelgateway defines the port through which application services
// call a language-model provider. It carries only transport-neutral request and
// response shapes plus content extraction; provider SDKs and HTTP live in
// adapters. Domain packages never import this package.
package modelgateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Errors returned by gateways. Application layers map them to stable
// application error codes; no provider secret or raw candidate content may be
// placed in an error message.
var (
	ErrNotConfigured = errors.New("model gateway: not configured")
	ErrInvalidConfig = errors.New("model gateway: invalid configuration")
	ErrUpstream      = errors.New("model gateway: upstream error")
	ErrBadResponse   = errors.New("model gateway: bad response")
	ErrEmptyResponse = errors.New("model gateway: empty response")
	ErrTooLarge      = errors.New("model gateway: response too large")
	ErrTimeout       = errors.New("model gateway: timeout")
)

// Message is one chat message. Content is transient: it is sent to the model
// and never persisted by the gateway.
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Request is one completion call.
type Request struct {
	TenantID string
	// Kind is the logical agent (for example "screening_agent"); adapters may
	// route it to a specialised model id.
	Kind        string
	Model       string // optional explicit override
	Messages    []Message
	JSONMode    bool
	Temperature float64 // <= 0 uses the adapter default
	MaxTokens   int     // <= 0 uses the adapter default
}

// Usage is the token usage reported by the provider. Providers that omit usage
// fields report zero, never an invented estimate.
type Usage struct {
	PromptTokens     int
	CompletionTokens int
}

// Response is the provider's reply.
type Response struct {
	Provider string
	Model    string
	Content  string
	Usage    Usage
}

// Gateway is the port implemented by provider adapters. It must not fabricate
// a response when unconfigured: it returns ErrNotConfigured.
type Gateway interface {
	Complete(ctx context.Context, req Request) (Response, error)
}

// ExtractJSON returns the JSON object contained in model content. Models
// sometimes wrap JSON in a markdown code fence or add prose; the substring from
// the first "{" to the last "}" is validated as a complete JSON object. If no
// valid object exists the response is rejected (never best-effort repaired).
func ExtractJSON(content string) (string, error) {
	s := strings.TrimSpace(content)
	if strings.HasPrefix(s, "```") {
		if nl := strings.IndexByte(s, '\n'); nl >= 0 {
			s = s[nl+1:]
		}
		if end := strings.LastIndex(s, "```"); end >= 0 {
			s = s[:end]
		}
		s = strings.TrimSpace(s)
	}
	start := strings.Index(s, "{")
	end := strings.LastIndex(s, "}")
	if start < 0 || end < start {
		return "", fmt.Errorf("%w: content is not a JSON object", ErrBadResponse)
	}
	candidate := s[start : end+1]
	if !json.Valid([]byte(candidate)) {
		return "", fmt.Errorf("%w: content is not valid JSON", ErrBadResponse)
	}
	return candidate, nil
}
