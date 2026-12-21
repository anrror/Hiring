package archtest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Domain packages must stay free of infrastructure and framework imports.
var forbiddenDomainImports = []string{
	"net/http", "database/sql", "github.com/jackc/pgx", "github.com/gin-gonic/gin",
	"github.com/go-chi/chi", "github.com/segmentio/kafka-go", "github.com/redis/go-redis",
	"google.golang.org/grpc", "github.com/anthropics", "openai",
}

var domainDirs = []string{
	"internal/interview/domain",
	"internal/evidence/domain",
	"internal/recruiting/domain",
	"internal/agent/domain",
	"internal/identity/domain",
	"internal/audit/domain",
	"internal/billing/domain",
	"internal/memory/domain",
	"internal/notifications/domain",
	"internal/platform/tenant",
}

func TestDomainPackagesArePure(t *testing.T) {
	root := findModuleRoot(t)
	for _, rel := range domainDirs {
		dir := filepath.Join(root, rel)
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read %s: %v", dir, err)
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
				continue
			}
			content, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				t.Fatalf("read %s: %v", e.Name(), err)
			}
			text := string(content)
			for _, imp := range forbiddenDomainImports {
				if strings.Contains(text, `"`+imp) {
					t.Errorf("%s/%s imports forbidden infrastructure package %q", rel, e.Name(), imp)
				}
			}
		}
	}
}

func findModuleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
}
