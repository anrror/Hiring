// Package tenant carries the authenticated tenant scope that every application
// and repository call must receive explicitly. The tenant id never comes from a
// client-supplied header: it is derived from a verified session/API key by the
// transport layer and injected into the Go context.
package tenant

import (
	"context"
	"errors"
	"strings"
)

type ID string

var ErrMissing = errors.New("tenant: missing tenant context")

type key struct{}

// With returns a child context carrying tenant t.
func With(ctx context.Context, t ID) context.Context {
	return context.WithValue(ctx, key{}, t)
}

// From extracts the tenant id from ctx.
func From(ctx context.Context) (ID, error) {
	t, ok := ctx.Value(key{}).(ID)
	if !ok || strings.TrimSpace(string(t)) == "" {
		return "", ErrMissing
	}
	return t, nil
}
