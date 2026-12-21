package httpapi

import (
	"net/http"
	"strings"

	"github.com/anrror/Hiring/go/internal/platform/apperr"
	"github.com/anrror/Hiring/go/internal/platform/auth"
)

// Machine (API key) authorization.
//
// Human principals are authorized by their tenant role inside the application
// services. Machine principals carry an explicit scope list, so the transport
// must also enforce that list: the services only see the recruiter role and
// cannot tell which operations a particular key was granted.
//
// The mapping is fail-closed: a machine request to a route that is not listed
// here is denied. Admin-only approvals are never grantable to a machine key.

// scopeRule describes what a route requires from a machine principal.
type scopeRule struct {
	scope     string
	humanOnly bool
}

// machineScopeFor returns the rule for a request. The path is matched after
// stripping the /api prefix; queries and the host are not considered.
func machineScopeFor(method, path string) (scopeRule, bool) {
	p := strings.TrimPrefix(path, "/api")
	// Routes with actions: /resource/{id}/{action}
	segs := strings.Split(strings.Trim(p, "/"), "/")
	if len(segs) >= 1 && segs[0] == "jobs" {
		if len(segs) == 3 {
			switch segs[2] {
			case "submit", "publish":
				return scopeRule{scope: "jobs:write"}, true
			case "pause", "resume", "close":
				return scopeRule{scope: "jobs:write"}, true
			case "approve":
				return scopeRule{humanOnly: true}, true
			default:
				return scopeRule{}, false
			}
		}
		switch method {
		case http.MethodGet:
			return scopeRule{scope: "jobs:read"}, true
		case http.MethodPost:
			return scopeRule{scope: "jobs:write"}, true
		}
		return scopeRule{}, false
	}
	if len(segs) >= 1 && segs[0] == "applications" {
		if len(segs) == 3 && segs[2] == "move" {
			return scopeRule{scope: "applications:write"}, true
		}
		if len(segs) == 1 && method == http.MethodPost {
			return scopeRule{scope: "applications:write"}, true
		}
		return scopeRule{}, false
	}
	if len(segs) >= 1 && segs[0] == "interviews" {
		if len(segs) == 3 {
			switch segs[2] {
			case "transcript":
				if method == http.MethodGet {
					return scopeRule{scope: "interviews:read"}, true
				}
				return scopeRule{scope: "interviews:write"}, true
			case "consent", "decline", "withdraw", "start-review", "complete", "cancel", "observers":
				return scopeRule{scope: "interviews:write"}, true
			}
			return scopeRule{}, false
		}
		switch method {
		case http.MethodGet:
			return scopeRule{scope: "interviews:read"}, true
		case http.MethodPost:
			return scopeRule{scope: "interviews:write"}, true
		}
		return scopeRule{}, false
	}
	if len(segs) >= 1 && segs[0] == "evaluations" {
		if len(segs) == 1 && method == http.MethodPost {
			return scopeRule{scope: "evaluations:write"}, true
		}
		if len(segs) == 2 && method == http.MethodGet {
			return scopeRule{scope: "evaluations:read"}, true
		}
		if len(segs) == 3 {
			switch segs[2] {
			case "ai-draft", "review", "submit":
				return scopeRule{scope: "evaluations:write"}, true
			}
			return scopeRule{}, false
		}
		return scopeRule{}, false
	}
	if len(segs) >= 1 && segs[0] == "offers" {
		if len(segs) == 1 && method == http.MethodPost {
			return scopeRule{scope: "offers:write"}, true
		}
		if len(segs) == 3 {
			switch segs[2] {
			case "submit", "send", "accept", "decline", "withdraw", "update":
				return scopeRule{scope: "offers:write"}, true
			case "approve":
				return scopeRule{humanOnly: true}, true
			}
			return scopeRule{}, false
		}
		return scopeRule{}, false
	}
	if len(segs) >= 1 && segs[0] == "agent-runs" {
		if len(segs) == 1 && method == http.MethodPost {
			return scopeRule{scope: "agent:write"}, true
		}
		if len(segs) == 1 && method == http.MethodGet {
			return scopeRule{scope: "agent:read"}, true
		}
		if len(segs) == 2 && method == http.MethodGet {
			return scopeRule{scope: "agent:read"}, true
		}
		if len(segs) == 3 {
			switch segs[2] {
			case "complete", "execute":
				return scopeRule{scope: "agent:write"}, true
			case "approve", "reject":
				return scopeRule{humanOnly: true}, true
			}
			return scopeRule{}, false
		}
		return scopeRule{}, false
	}
	// audit, usage, auth and everything else are never machine-accessible.
	return scopeRule{}, false
}

// authorizeMachine enforces the scope rule for a machine principal. Human
// principals are unaffected.
func authorizeMachine(p auth.Principal, method, path string) error {
	if !p.Machine {
		return nil
	}
	rule, ok := machineScopeFor(method, path)
	if !ok {
		return apperr.Forbidden("api key is not permitted for this endpoint")
	}
	if rule.humanOnly {
		return apperr.Forbidden("this action requires a human user")
	}
	if !p.HasScope(rule.scope) {
		return apperr.Forbidden("api key lacks scope " + rule.scope)
	}
	return nil
}
