package outbox

import "context"

// minimalStore implements only the base Store (no claim/dead-letter support) to
// pin the optional-extension contract.
type minimalStore struct{}

func (minimalStore) Append(context.Context, Entry) error           { return nil }
func (minimalStore) Pending(context.Context, int) ([]Entry, error) { return nil, nil }
func (minimalStore) MarkPublished(context.Context, string) error   { return nil }
func (minimalStore) MarkFailed(context.Context, string, string) error {
	return nil
}
