package application

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"strings"
	"time"

	auditdomain "github.com/anrror/Hiring/go/internal/audit/domain"
	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
)

// Audit export is the tenant's own audit chain as a CSV file, matching the
// Node product's /api/audit/export: only admins and auditors may export; the
// export's own occurrence is appended to the chain as audit.exported; metadata
// cells are JSON and every cell is CSV-quoted with embedded quotes doubled.
//
// The chain is verified by List before any row is written, so an export can
// never present rows from a broken hash chain. Rows are newest first (the same
// order List returns), bounded to 500, and the optional action filter matches
// the same prefix semantics the Node product uses.

const auditExportLimit = 500

var auditExportHeader = []string{"time", "action", "actor_type", "actor_id", "entity_type", "entity_id", "tenant_id", "metadata"}

// ExportAudit returns the CSV document for the caller's tenant.
func (s *Service) ExportAudit(ctx context.Context, actionFilter string) (string, error) {
	p, tid, err := auth.Guard(ctx, auth.RoleAdmin, auth.RoleAuditor)
	if err != nil {
		return "", err
	}
	if p.Machine {
		return "", apperr.Forbidden("api keys cannot export the audit log")
	}
	// List verifies the hash chain; anything upstream of the export cut must be
	// intact before rows are serialized.
	entries, err := s.List(ctx, auditExportLimit)
	if err != nil {
		return "", err
	}
	filter := strings.TrimSpace(actionFilter)
	var b strings.Builder
	b.WriteString("\uFEFF") // UTF-8 BOM so spreadsheet tools detect the encoding
	w := csv.NewWriter(&b)
	w.UseCRLF = true
	if err := w.Write(auditExportHeader); err != nil {
		return "", apperr.Internal(err)
	}
	matched := 0
	// List returns the verified chain window in insertion order (oldest first)
	// so VerifyChain works; the export is newest first like the JSON list view.
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		if filter != "" && !strings.HasPrefix(e.Action, filter) {
			continue
		}
		meta, err := json.Marshal(e.Metadata)
		if err != nil {
			return "", apperr.Internal(err)
		}
		row := []string{
			e.OccurredAt.UTC().Format(time.RFC3339Nano),
			e.Action,
			string(e.ActorType),
			e.ActorID,
			e.EntityType,
			e.EntityID,
			e.TenantID,
			string(meta),
		}
		if err := w.Write(row); err != nil {
			return "", apperr.Internal(err)
		}
		matched++
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return "", apperr.Internal(err)
	}
	// Record the export itself. The entry is appended after the rows were read,
	// so the returned CSV is a faithful snapshot of what was exported.
	actorType, _ := p.AuditActor()
	if err := s.Record(ctx, string(tid), auditdomain.ActorType(actorType), p.UserID, "audit.exported", "audit_log", "",
		map[string]any{"action_filter": filter, "rows": matched}); err != nil {
		return "", err
	}
	return b.String(), nil
}
