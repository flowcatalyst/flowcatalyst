package operations

import (
	"context"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/usage"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// CloseStatementCommand closes one client's statement of a closed period.
type CloseStatementCommand struct {
	ClientID string    `json:"clientId"`
	Period   time.Time `json:"period"`
}

// CloseStatement writes the client's statement of the period (its lines copied from the month
// counters and the period's adjustments) and emits [StatementClosed], in one transaction. Only
// the close job runs it, for a period it has marked closed (so the counters no longer change);
// a second run for the same client and period fails on the unique key and writes nothing.
func CloseStatement(statements *usage.Statements, clients *client.Repository, now func() time.Time) usecaseop.Operation[CloseStatementCommand, StatementClosed] {
	return usecaseop.Operation[CloseStatementCommand, StatementClosed]{
		Name:      "CloseUsageStatement",
		Validate:  func(context.Context, CloseStatementCommand) error { return nil },
		Authorize: usecaseop.Public[CloseStatementCommand], // the close job's, never a route's
		Execute: func(ctx context.Context, cmd CloseStatementCommand, ec usecase.ExecutionContext) (usecaseop.Plan[StatementClosed], error) {
			closed, err := statements.IsClosed(ctx, cmd.Period)
			if err != nil {
				return nil, usecase.Internal("REPO", "period lookup failed", err)
			}
			if !closed {
				return nil, usecase.Conflict("PERIOD_OPEN", "the period "+usage.Period(cmd.Period)+" is not closed")
			}
			lines, err := statements.Compute(ctx, cmd.ClientID, cmd.Period)
			if err != nil {
				return nil, usecase.Internal("REPO", "statement compute failed", err)
			}
			cl, err := clients.FindByID(ctx, cmd.ClientID)
			if err != nil {
				return nil, usecase.Internal("REPO", "client lookup failed", err)
			}
			identifier := ""
			if cl != nil {
				identifier = cl.Identifier
			}
			st := usage.NewClosedStatement(cmd.ClientID, cmd.Period, now())
			st.Lines = len(lines)
			event := StatementClosed{
				usageEvent:  newUsageEvent(ec, StatementClosedType, "platform.usage.statement."+st.ID, cmd.ClientID),
				StatementID: st.ID, ClientIdentifier: identifier, Period: usage.Period(st.Period),
				ClosedAt: st.ClosedAt, Lines: st.Lines,
			}
			return usecaseop.Save(st, statements, event), nil
		},
	}
}
