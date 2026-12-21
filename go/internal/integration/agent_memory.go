package integration

import (
	"context"

	agentapp "github.com/anrror/Hiring/go/internal/agent/application"
	memoryapp "github.com/anrror/Hiring/go/internal/memory/application"
)

// agentMemory adapts the Hiring Memory context to the Agent context's
// MemoryProvider port. Agent never imports Memory; this adapter is the only
// place that knows both contexts. Only active entries are exposed, so retired
// guidance cannot become prompt context.
type agentMemory struct {
	memory *memoryapp.Service
}

func newAgentMemory(m *memoryapp.Service) agentapp.MemoryProvider {
	return &agentMemory{memory: m}
}

// ActiveMemory returns the tenant's active hiring memory for prompt context.
// It runs under a tenant-scoped internal context because the memory repository
// requires the tenant; the run itself already verified the caller's tenant.
func (a *agentMemory) ActiveMemory(ctx context.Context, tenantID string, limit int) ([]agentapp.MemoryEntry, error) {
	rows, err := a.memory.ListActiveForTenant(ctx, tenantID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]agentapp.MemoryEntry, 0, len(rows))
	for _, m := range rows {
		out = append(out, agentapp.MemoryEntry{Kind: m.Kind, Title: m.Title, Content: m.Content})
	}
	return out, nil
}
