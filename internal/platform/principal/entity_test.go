package principal

import "testing"

// A new user reaches no application until one (or all) is granted explicitly:
// creating or syncing a user must never hand out all-applications access.
func TestNewUserHasNoApplicationAccess(t *testing.T) {
	for _, scope := range []UserScope{ScopeAnchor, ScopePartner, ScopeClient} {
		p := NewUser("someone@example.com", scope)
		if p.AllApplications {
			t.Errorf("%s: AllApplications = true, want false", scope)
		}
		if len(p.AccessibleApplicationIDs) != 0 {
			t.Errorf("%s: AccessibleApplicationIDs = %v, want none", scope, p.AccessibleApplicationIDs)
		}
	}
}
