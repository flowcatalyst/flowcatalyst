package operations

import (
	"context"
	"strings"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/connection"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// The refusals of a status change made from the wrong status, and of a new
// direct job naming a DISABLED connection (owner's ruling 2026-12-10).
const (
	ConnectionDisabledCode = "CONNECTION_DISABLED"
	ConnectionPausedCode   = "CONNECTION_PAUSED"
)

// StatusCommand is the input of the status changes: pause, activate, disable
// and enable.
type StatusCommand struct {
	ID string `json:"id"`
}

// The commands keep their own names for the callers.
type (
	PauseCommand    = StatusCommand
	ActivateCommand = StatusCommand
	DisableCommand  = StatusCommand
	EnableCommand   = StatusCommand
)

func validateStatusCommand(_ context.Context, cmd StatusCommand) error {
	if strings.TrimSpace(cmd.ID) == "" {
		return usecase.Validation("ID_REQUIRED", "id is required")
	}
	return nil
}

// findForStatusChange loads the connection and checks the caller reaches its
// client. The coarse "may update connections" permission is on the
// controller.
func findForStatusChange(ctx context.Context, repo *connection.Repository, id string) (*connection.Connection, error) {
	c, err := repo.FindByID(ctx, id)
	if err != nil {
		return nil, usecase.Internal("REPO", "find_by_id failed", err)
	}
	if c == nil {
		return nil, httperror.NotFound("Connection", id)
	}
	if err := auth.CheckScopeAccess(auth.FromContext(ctx), ids.StringPtr(c.ClientID)); err != nil {
		return nil, err
	}
	return c, nil
}

// RefuseDisabled is the refusal of a new direct dispatch job (the API, an
// outbox DISPATCH_JOB, a function's fn.dispatch, an ingestion's target)
// naming a DISABLED connection: 409 CONNECTION_DISABLED, nil when the
// connection takes new jobs (ACTIVE, or PAUSED, which holds them). A refusal
// rather than a dropped job, so the caller knows and keeps the work.
func RefuseDisabled(c *connection.Connection) error {
	if c.AcceptsNewJobs() {
		return nil
	}
	return usecase.Conflict(ConnectionDisabledCode,
		"connection "+c.Code+" is disabled and takes no new jobs; enable it, or send the job later")
}
