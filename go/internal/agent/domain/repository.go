package domain

import (
	"context"
	"errors"
)

var (
	ErrNotFound        = errors.New("agent: not found")
	ErrVersionConflict = errors.New("agent: version conflict")
)

type RunRepository interface {
	Save(ctx context.Context, tenantID string, r *AgentRun) error
	FindByID(ctx context.Context, tenantID, id string) (*AgentRun, error)
	List(ctx context.Context, tenantID string, limit int) ([]*AgentRun, error)
}
