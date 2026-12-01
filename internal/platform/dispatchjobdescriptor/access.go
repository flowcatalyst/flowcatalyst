package dispatchjobdescriptor

import (
	"context"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// ApplicationLookup is the one application read the access rules need: a
// descriptor names its application by code, a principal is bound to
// applications by id.
type ApplicationLookup interface {
	FindByCode(ctx context.Context, code string) (*application.Application, error)
}

// Reach answers whether a caller reaches a descriptor's application. A caller
// with all-applications access reaches every one (no read); an
// application-scoped caller (an application's service account) only the
// applications it is bound to, and never an application code that names no
// application. Answers are remembered for the life of one Reach, so a list
// resolves each application once.
type Reach struct {
	ac   *auth.AuthContext
	apps ApplicationLookup
	seen map[string]bool
}

// NewReach builds a per-request reach check for ac.
func NewReach(ac *auth.AuthContext, apps ApplicationLookup) *Reach {
	return &Reach{ac: ac, apps: apps, seen: map[string]bool{}}
}

// Reaches reports whether the caller reaches the application with this code.
func (r *Reach) Reaches(ctx context.Context, applicationCode string) (bool, error) {
	if r.ac == nil {
		return false, nil
	}
	if !r.ac.IsApplicationScoped() {
		return true, nil
	}
	if ok, done := r.seen[applicationCode]; done {
		return ok, nil
	}
	if r.apps == nil {
		return false, usecase.Internal("WIRING", "application lookup not configured", nil)
	}
	app, err := r.apps.FindByCode(ctx, applicationCode)
	if err != nil {
		return false, usecase.Internal("REPO", "find application by code failed", err)
	}
	ok := app != nil && r.ac.CanAccessApplication(string(app.ID))
	r.seen[applicationCode] = ok
	return ok, nil
}

// Check refuses a caller that does not reach the application.
func (r *Reach) Check(ctx context.Context, applicationCode string) error {
	ok, err := r.Reaches(ctx, applicationCode)
	if err != nil {
		return err
	}
	if !ok {
		return usecase.Authorization("SCOPE_FORBIDDEN", "no access to this descriptor's application")
	}
	return nil
}

// Visible keeps the descriptors whose application the caller reaches.
func (r *Reach) Visible(ctx context.Context, rows []DispatchJobDescriptor) ([]DispatchJobDescriptor, error) {
	kept := rows[:0:0]
	for _, d := range rows {
		ok, err := r.Reaches(ctx, d.ApplicationCode)
		if err != nil {
			return nil, err
		}
		if ok {
			kept = append(kept, d)
		}
	}
	return kept, nil
}

// CheckWrite is the resource-level check every write runs: descriptors are
// platform-wide (no client), so writing one is a platform-level act (anchor
// reach, as for event types), and the caller must reach the descriptor's
// application.
func CheckWrite(ctx context.Context, ac *auth.AuthContext, apps ApplicationLookup, applicationCode string) error {
	if err := auth.CheckScopeAccess(ac, nil); err != nil {
		return err
	}
	return NewReach(ac, apps).Check(ctx, applicationCode)
}
