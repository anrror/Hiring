package integration

import (
	"context"
	"errors"

	agentapp "github.com/anrror/Hiring/go/internal/agent/application"
	"github.com/anrror/Hiring/go/internal/platform/modelgateway"
)

// agentModelGateway adapts the platform model gateway to the Agent context's
// ModelInvoker port. It is the only integration file that knows both
// interfaces; Agent stays provider-agnostic.
type agentModelGateway struct {
	gw modelgateway.Gateway
}

func (a *agentModelGateway) Invoke(ctx context.Context, req agentapp.ModelRequest) (agentapp.ModelResult, error) {
	messages := make([]modelgateway.Message, 0, len(req.Messages))
	for _, m := range req.Messages {
		messages = append(messages, modelgateway.Message{Role: m.Role, Content: m.Content})
	}
	resp, err := a.gw.Complete(ctx, modelgateway.Request{
		TenantID: req.TenantID,
		Kind:     string(req.Kind),
		Messages: messages,
		JSONMode: req.JSONMode,
		// Temperature is left zero so the adapter's configured default
		// (LLM_TEMPERATURE) applies; the agent does not hard-code one.
	})
	if err != nil {
		switch {
		case errors.Is(err, modelgateway.ErrNotConfigured), errors.Is(err, modelgateway.ErrInvalidConfig):
			return agentapp.ModelResult{}, agentapp.ErrModelUnavailable
		case errors.Is(err, modelgateway.ErrTimeout):
			return agentapp.ModelResult{}, context.DeadlineExceeded
		default:
			return agentapp.ModelResult{}, err
		}
	}
	content := resp.Content
	if req.JSONMode {
		extracted, extractErr := modelgateway.ExtractJSON(resp.Content)
		if extractErr != nil {
			return agentapp.ModelResult{}, extractErr
		}
		content = extracted
	}
	return agentapp.ModelResult{
		Provider: resp.Provider, Model: resp.Model, Content: content,
		PromptTokens: resp.Usage.PromptTokens, CompletionTokens: resp.Usage.CompletionTokens,
	}, nil
}

// WithModelGateway enables real model execution for agent runs. It is called by
// the composition root only when a provider is fully configured; otherwise
// ExecuteRun returns an explicit 503 and no response is fabricated.
func (s *System) WithModelGateway(gw modelgateway.Gateway) *System {
	if gw == nil {
		return s
	}
	s.Agent.WithModelInvoker(&agentModelGateway{gw: gw})
	return s
}
