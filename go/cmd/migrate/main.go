// Command migrate applies SQL migrations to the configured PostgreSQL database.
// It uses the migrator DSN (owner role), never the application role.
package main

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/anrror/Hiring/go/internal/platform/postgres"
)

func main() {
	dsn := os.Getenv("POSTGRES_MIGRATOR_DSN")
	if dsn == "" {
		log.Fatal("POSTGRES_MIGRATOR_DSN is required")
	}
	dir := os.Getenv("MIGRATIONS_DIR")
	if dir == "" {
		dir = "migrations"
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.sql"))
	if err != nil {
		log.Fatal(err)
	}
	if len(files) == 0 {
		log.Fatalf("no migrations found in %s", dir)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := postgres.Migrate(ctx, dsn, files...); err != nil {
		log.Fatal(err)
	}
	log.Printf("applied %d migration files from %s", len(files), dir)
}
