package operations

import (
	"context"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/connection"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// PauseConnection holds a connection's jobs: its subscriptions still make
// jobs and direct jobs naming it are still created, and they wait PENDING
// until it is activated. From any status. Emits [ConnectionPaused], also
// when it was already paused.
func PauseConnection(repo *connection.Repository) usecaseop.Operation[PauseCommand, ConnectionPaused] {
	return usecaseop.Operation[PauseCommand, ConnectionPaused]{
		Name:      "PauseConnection",
		Validate:  validateStatusCommand,
		Authorize: usecaseop.Public[PauseCommand],
		Execute: func(ctx context.Context, cmd PauseCommand, ec usecase.ExecutionContext) (usecaseop.Plan[ConnectionPaused], error) {
			c, err := findForStatusChange(ctx, repo, cmd.ID)
			if err != nil {
				return nil, err
			}
			c.Pause()
			event := ConnectionPaused{
				Metadata:     usecase.NewEventMetadata(ec, ConnectionPausedType, Source, subjectFor(c.ID)),
				ConnectionID: c.ID,
			}
			return usecaseop.Save(c, repo, event), nil
		},
	}
}
