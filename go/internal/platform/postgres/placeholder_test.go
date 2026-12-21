package postgres

import (
	"context"
	"errors"
	"testing"
)

func TestMigrateRequiresDSN(t *testing.T) {
	if err := Migrate(context.Background(), ""); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("err = %v, want ErrNotConfigured", err)
	}
}

func TestMigrateNeedsFiles(t *testing.T) {
	if err := Migrate(context.Background(), "postgres://example"); err == nil {
		t.Fatal("Migrate with no files must fail")
	}
	// The guards must remain documented as executable intent list.
	if len(RequiredTenantGuards) < 4 {
		t.Fatalf("guards = %d", len(RequiredTenantGuards))
	}
}
