package operations

import (
	"context"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/connection"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// DisableConnection turns a connection off (owner's ruling 2026-12-10): its
// subscriptions make no jobs, and a new direct job naming it is refused
// (RefuseDisabled). Jobs already PENDING on it are held, not deleted. From
// any status. Emits [ConnectionDisabled], also when it was already disabled.
func DisableConnection(repo *connection.Repository) usecaseop.Operation[DisableCommand, ConnectionDisabled] {
	return usecaseop.Operation[DisableCommand, ConnectionDisabled]{
		Name:      "DisableConnection",
		Validate:  validateStatusCommand,
		Authorize: usecaseop.Public[DisableCommand],
		Execute: func(ctx context.Context, cmd DisableCommand, ec usecase.ExecutionContext) (usecaseop.Plan[ConnectionDisabled], error) {
			c, err := findForStatusChange(ctx, repo, cmd.ID)
			if err != nil {
				return nil, err
			}
			c.Disable()
			event := ConnectionDisabled{
				Metadata:     usecase.NewEventMetadata(ec, ConnectionDisabledType, Source, subjectFor(c.ID)),
				ConnectionID: c.ID,
			}
			return usecaseop.Save(c, repo, event), nil
		},
	}
}
