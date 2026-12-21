package httpapi

import (
	"context"

	identityapp "github.com/anrror/Hiring/go/internal/identity/application"
	"github.com/anrror/Hiring/go/internal/platform/auth"
	"github.com/anrror/Hiring/go/internal/platform/tenant"
)

// createRoleMember provisions a membership of the given role in tnt_a using
// the identity application (the same path the admin API uses), so tests can
// exercise role visibility and machine scope boundaries.
func (h *harness) createRoleMember(email, role string) {
	h.t.Helper()
	ctx := tenant.With(context.Background(), tenant.ID("tnt_a"))
	ctx = auth.With(ctx, auth.Principal{UserID: "boot-admin", TenantID: "tnt_a", Role: auth.RoleAdmin})
	if _, err := h.ident.CreateMember(ctx, identityapp.CreateMemberRequest{
		Email: email, Name: role, Password: "secret123", Role: role,
	}); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) createAuditor(email string)  { h.createRoleMember(email, "auditor") }
func (h *harness) createObserver(email string) { h.createRoleMember(email, "observer") }
