package operations

import (
	"context"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/connection"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// EnableConnection turns a disabled connection back on: DISABLED becomes
// ACTIVE (an ACTIVE one stays so) and the jobs held on it are released. A
// PAUSED connection is refused 409 CONNECTION_PAUSED: it is released with
// activate. Emits [ConnectionEnabled].
func EnableConnection(repo *connection.Repository) usecaseop.Operation[EnableCommand, ConnectionEnabled] {
	return usecaseop.Operation[EnableCommand, ConnectionEnabled]{
		Name:      "EnableConnection",
		Validate:  validateStatusCommand,
		Authorize: usecaseop.Public[EnableCommand],
		Execute: func(ctx context.Context, cmd EnableCommand, ec usecase.ExecutionContext) (usecaseop.Plan[ConnectionEnabled], error) {
			c, err := findForStatusChange(ctx, repo, cmd.ID)
			if err != nil {
				return nil, err
			}
			if err := c.Enable(); err != nil {
				return nil, usecase.BusinessRule(ConnectionPausedCode,
					"connection "+c.Code+" is paused; activate it (POST /api/connections/"+c.ID+"/activate) to release its held jobs")
			}
			event := ConnectionEnabled{
				Metadata:     usecase.NewEventMetadata(ec, ConnectionEnabledType, Source, subjectFor(c.ID)),
				ConnectionID: c.ID,
			}
			return usecaseop.Save(c, repo, event), nil
		},
	}
}
