package operations

import (
	"context"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/connection"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// ActivateConnection releases a paused connection's held jobs: PAUSED
// becomes ACTIVE (an ACTIVE one stays so). A DISABLED connection is refused
// 409 CONNECTION_DISABLED: it is turned on with enable. Emits
// [ConnectionActivated].
func ActivateConnection(repo *connection.Repository) usecaseop.Operation[ActivateCommand, ConnectionActivated] {
	return usecaseop.Operation[ActivateCommand, ConnectionActivated]{
		Name:      "ActivateConnection",
		Validate:  validateStatusCommand,
		Authorize: usecaseop.Public[ActivateCommand],
		Execute: func(ctx context.Context, cmd ActivateCommand, ec usecase.ExecutionContext) (usecaseop.Plan[ConnectionActivated], error) {
			c, err := findForStatusChange(ctx, repo, cmd.ID)
			if err != nil {
				return nil, err
			}
			if err := c.Activate(); err != nil {
				return nil, usecase.BusinessRule(ConnectionDisabledCode,
					"connection "+c.Code+" is disabled; enable it (POST /api/connections/"+c.ID+"/enable) to turn it back on")
			}
			event := ConnectionActivated{
				Metadata:     usecase.NewEventMetadata(ec, ConnectionActivatedType, Source, subjectFor(c.ID)),
				ConnectionID: c.ID,
			}
			return usecaseop.Save(c, repo, event), nil
		},
	}
}
