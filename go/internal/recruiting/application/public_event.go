package application

import (
	"context"

	"github.com/anrror/Hiring/go/internal/platform/auth"
)

// publicActorContext returns a context carrying a synthetic candidate principal.
// The public careers surface has no signed-in user; the candidate is the actor
// of their own application. The principal is marked Candidate so auth.Guard is
// not satisfied by it (a candidate cannot exercise tenant use cases); it exists
// only so EventMetadata attaches actor_type=candidate and the candidate id.
func publicActorContext(ctx context.Context, candidateID string) context.Context {
	return auth.With(ctx, auth.Principal{UserID: candidateID, Role: auth.RoleObserver, Candidate: true})
}
