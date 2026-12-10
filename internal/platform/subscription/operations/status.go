package operations

import (
	"context"
	"strings"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// The refusals of a status change made from the wrong status (owner's ruling
// 2026-12-10): a DISABLED subscription is turned on with enable, a PAUSED
// one released with resume.
const (
	SubscriptionDisabledCode = "SUBSCRIPTION_DISABLED"
	SubscriptionPausedCode   = "SUBSCRIPTION_PAUSED"
)

// StatusCommand is the input of the status changes: pause, resume, disable
// and enable.
type StatusCommand struct {
	ID string `json:"id"`
}

// The commands keep their own names for the callers.
type (
	PauseCommand   = StatusCommand
	ResumeCommand  = StatusCommand
	DisableCommand = StatusCommand
	EnableCommand  = StatusCommand
)

func validateStatusCommand(_ context.Context, cmd StatusCommand) error {
	if strings.TrimSpace(cmd.ID) == "" {
		return usecase.Validation("ID_REQUIRED", "id is required")
	}
	return nil
}

// findForStatusChange loads the subscription and checks the caller reaches
// its client. The coarse "may write subscriptions" permission is on the
// controller.
func findForStatusChange(ctx context.Context, repo *subscription.Repository, id string) (*subscription.Subscription, error) {
	s, err := repo.FindByID(ctx, id)
	if err != nil {
		return nil, usecase.Internal("REPO", "find_by_id failed", err)
	}
	if s == nil {
		return nil, httperror.NotFound("Subscription", id)
	}
	if err := auth.CheckScopeAccess(auth.FromContext(ctx), ids.StringPtr(s.ClientID)); err != nil {
		return nil, err
	}
	return s, nil
}
