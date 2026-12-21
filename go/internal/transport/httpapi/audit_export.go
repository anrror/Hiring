package httpapi

import (
	"net/http"
	"strings"
	"time"

	"github.com/anrror/Hiring/go/internal/platform/apperr"
)

// handleAuditExport serves GET /api/audit/export: the tenant's audit chain as a
// CSV attachment. Only admins and auditors may export (enforced by the audit
// service); every export records audit.exported in the chain. This route is not
// in the machine scope table, so API keys are refused (fail closed).
func (s *Server) handleAuditExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, apperr.Invalid("method not allowed"))
		return
	}
	action := strings.TrimSpace(r.URL.Query().Get("action"))
	body, err := s.sys.Audit.ExportAudit(r.Context(), action)
	if err != nil {
		writeError(w, err)
		return
	}
	filename := "interviewos-audit-" + time.Now().UTC().Format("2006-01-02") + ".csv"
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(body))
}
