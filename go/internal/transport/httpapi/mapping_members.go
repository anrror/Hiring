package httpapi

import (
	identityapp "github.com/anrror/Hiring/go/internal/identity/application"
)

// identityCreateMemberRequest builds the application request for a new tenant
// member. Kept in transport so the handler stays free of request structs.
func identityCreateMemberRequest(email, name, password, role string) identityapp.CreateMemberRequest {
	return identityapp.CreateMemberRequest{Email: email, Name: name, Password: password, Role: role}
}
