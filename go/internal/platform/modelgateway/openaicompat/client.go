// Package openaicompat implements the model gateway port against an
// OpenAI-compatible /chat/completions endpoint. It is the only package that
// knows the provider wire format; it never invents a response when unconfigured
// and never includes the API key in errors.
package openaicompat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/anrror/Hiring/go/internal/platform/modelgateway"
)

// Config is the adapter configuration, sourced from the environment at the
// composition root. BaseURL must include the version prefix (for example
// https://api.deepseek.com/v1).
type Config struct {
	BaseURL     string
	APIKey      string
	Model       string
	Temperature float64
	MaxTokens   int
	Timeout     time.Duration
	// RoleModels optionally routes an agent kind to a dedicated model id:
	// "job_intake" -> orchestrator, "review_agent" -> evidence,
	// "screening_agent"/"sourcing_agent"/"copilot" -> agents.
	RoleModels map[string]string
}

// Client implements modelgateway.Gateway.
type Client struct {
	baseURL     string
	apiKey      string
	model       string
	temperature float64
	maxTokens   int
	timeout     time.Duration
	httpClient  *http.Client
	roleModels  map[string]string
}

const maxResponseBytes = 8 << 20

// New validates the configuration. A missing base URL, API key or model is an
// explicit configuration error, never a silent fallback.
func New(cfg Config) (*Client, error) {
	if strings.TrimSpace(cfg.BaseURL) == "" || strings.TrimSpace(cfg.APIKey) == "" || strings.TrimSpace(cfg.Model) == "" {
		return nil, fmt.Errorf("%w: LLM_BASE_URL, LLM_API_KEY and LLM_MODEL are required", modelgateway.ErrInvalidConfig)
	}
	if cfg.Temperature < 0 || cfg.Temperature > 2 {
		return nil, fmt.Errorf("%w: temperature must be between 0 and 2", modelgateway.ErrInvalidConfig)
	}
	if cfg.MaxTokens < 0 || cfg.MaxTokens > 200000 {
		return nil, fmt.Errorf("%w: max tokens out of range", modelgateway.ErrInvalidConfig)
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 180 * time.Second
	}
	roles := map[string]string{}
	for k, v := range cfg.RoleModels {
		if strings.TrimSpace(v) != "" {
			roles[k] = strings.TrimSpace(v)
		}
	}
	return &Client{
		baseURL: strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/"), apiKey: cfg.APIKey,
		model: strings.TrimSpace(cfg.Model), temperature: cfg.Temperature, maxTokens: cfg.MaxTokens,
		timeout: cfg.Timeout, httpClient: &http.Client{}, roleModels: roles,
	}, nil
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatRequest struct {
	Model       string         `json:"model"`
	Temperature float64        `json:"temperature,omitempty"`
	Messages    []chatMessage  `json:"messages"`
	ResponseFmt map[string]any `json:"response_format,omitempty"`
	MaxTokens   int            `json:"max_tokens,omitempty"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
	Error struct {
		Message string `json:"message"`
	} `json:"error"`
}

// modelFor resolves the model id for a run kind.
func (c *Client) modelFor(kind, override string) string {
	if strings.TrimSpace(override) != "" {
		return strings.TrimSpace(override)
	}
	if m, ok := c.roleModels[kind]; ok && m != "" {
		return m
	}
	return c.model
}

// Complete calls the provider. When JSONMode is set it first requests a JSON
// object; gateways that reject response_format (400/422/501) are retried once
// without it. Other failures are not retried to avoid duplicate billing.
func (c *Client) Complete(ctx context.Context, req modelgateway.Request) (modelgateway.Response, error) {
	if len(req.Messages) == 0 {
		return modelgateway.Response{}, fmt.Errorf("%w: messages are required", modelgateway.ErrInvalidConfig)
	}
	temperature := req.Temperature
	if temperature <= 0 {
		temperature = c.temperature
	}
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = c.maxTokens
	}
	model := c.modelFor(req.Kind, req.Model)
	run := func(withJSON bool) (modelgateway.Response, int, error) {
		payload := chatRequest{Model: model, Temperature: temperature, MaxTokens: maxTokens}
		for _, m := range req.Messages {
			payload.Messages = append(payload.Messages, chatMessage{Role: m.Role, Content: m.Content})
		}
		if withJSON && req.JSONMode {
			payload.ResponseFmt = map[string]any{"type": "json_object"}
		}
		raw, err := json.Marshal(payload)
		if err != nil {
			return modelgateway.Response{}, 0, fmt.Errorf("%w: encode request", modelgateway.ErrInvalidConfig)
		}
		callCtx, cancel := context.WithTimeout(ctx, c.timeout)
		defer cancel()
		httpReq, err := http.NewRequestWithContext(callCtx, http.MethodPost, c.baseURL+"/chat/completions", bytes.NewReader(raw))
		if err != nil {
			return modelgateway.Response{}, 0, fmt.Errorf("%w: build request", modelgateway.ErrInvalidConfig)
		}
		httpReq.Header.Set("Content-Type", "application/json")
		httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)
		resp, err := c.httpClient.Do(httpReq)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(callCtx.Err(), context.DeadlineExceeded) {
				return modelgateway.Response{}, 0, fmt.Errorf("%w: provider timed out", modelgateway.ErrTimeout)
			}
			if errors.Is(err, context.Canceled) {
				return modelgateway.Response{}, 0, fmt.Errorf("%w: request canceled", modelgateway.ErrUpstream)
			}
			// The net/http error can contain the URL; never the API key (it is
			// only in a header), but keep the message generic anyway.
			return modelgateway.Response{}, 0, fmt.Errorf("%w: provider unreachable", modelgateway.ErrUpstream)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
		if err != nil {
			return modelgateway.Response{}, 0, fmt.Errorf("%w: read response", modelgateway.ErrUpstream)
		}
		if len(body) > maxResponseBytes {
			return modelgateway.Response{}, 0, fmt.Errorf("%w: response too large", modelgateway.ErrTooLarge)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return modelgateway.Response{}, resp.StatusCode, fmt.Errorf("%w: provider returned status %d", modelgateway.ErrUpstream, resp.StatusCode)
		}
		var parsed chatResponse
		if err := json.Unmarshal(body, &parsed); err != nil {
			return modelgateway.Response{}, resp.StatusCode, fmt.Errorf("%w: body is not JSON", modelgateway.ErrBadResponse)
		}
		if len(parsed.Choices) == 0 || strings.TrimSpace(parsed.Choices[0].Message.Content) == "" {
			return modelgateway.Response{}, resp.StatusCode, fmt.Errorf("%w: no content", modelgateway.ErrEmptyResponse)
		}
		if parsed.Usage.PromptTokens < 0 || parsed.Usage.CompletionTokens < 0 {
			return modelgateway.Response{}, resp.StatusCode, fmt.Errorf("%w: negative usage", modelgateway.ErrBadResponse)
		}
		return modelgateway.Response{
			Provider: "openai-compatible", Model: model, Content: parsed.Choices[0].Message.Content,
			Usage: modelgateway.Usage{PromptTokens: parsed.Usage.PromptTokens, CompletionTokens: parsed.Usage.CompletionTokens},
		}, resp.StatusCode, nil
	}
	out, status, err := run(true)
	if err == nil {
		return out, nil
	}
	if req.JSONMode && errors.Is(err, modelgateway.ErrUpstream) && (status == http.StatusBadRequest || status == http.StatusUnprocessableEntity || status == http.StatusNotImplemented) {
		out, _, retryErr := run(false)
		return out, retryErr
	}
	return modelgateway.Response{}, err
}

var _ modelgateway.Gateway = (*Client)(nil)
