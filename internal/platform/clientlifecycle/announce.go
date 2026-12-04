package clientlifecycle

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// Concerned names the (application, client) pairs whose answer a change can
// alter (docs/client-lifecycle-spec.md section 4.2).
type Concerned struct {
	ClientID string
	// ApplicationIDs are the applications named by the change.
	ApplicationIDs []string
	// AllApplications adds every application with an entitlement row for the
	// client, enabled or not (a change of the client's own status).
	AllApplications bool
}

// Concern is a domain event that can change what the platform says about a
// client to an application. The platform's event sink announces it: when it
// writes such an event it raises the revisions of the pairs concerned and
// writes one addressed [ClientChanged] per application, in the same
// transaction, so no use case can change an answer without announcing it.
type Concern interface {
	LifecycleConcern() Concerned
}

// Announce raises the revision of each pair cause concerns and returns the
// announcements to write, one per application that exists, in application id
// order. Called by the sink inside the cause's transaction.
func Announce(ctx context.Context, tx pgx.Tx, cause usecase.DomainEvent, c Concerned) ([]ClientChanged, error) {
	if c.ClientID == "" || (!c.AllApplications && len(c.ApplicationIDs) == 0) {
		return nil, nil
	}
	appIDs := c.ApplicationIDs
	if appIDs == nil {
		appIDs = []string{}
	}
	rows, err := dbq.New(tx).ClientLifecycleRaiseRevisions(ctx, dbq.ClientLifecycleRaiseRevisionsParams{
		ClientID:        c.ClientID,
		ChangedAt:       time.Now().UTC(),
		ApplicationIds:  appIDs,
		AllApplications: c.AllApplications,
	})
	if err != nil {
		return nil, err
	}
	// The announcement continues the cause's correlation, and the cause is
	// its causation.
	ec := usecase.ExecutionContext{
		CorrelationID: cause.CorrelationID(),
		CausationID:   cause.EventID(),
		PrincipalID:   cause.PrincipalID(),
		ExecutionID:   cause.ExecutionID(),
	}
	out := make([]ClientChanged, 0, len(rows))
	for _, row := range rows {
		out = append(out, ClientChanged{
			Metadata: usecase.NewEventMetadata(ec, ClientChangedType, Source, "platform.client."+c.ClientID),
			ClientID: c.ClientID,
			Audience: row.ApplicationCode,
		})
	}
	return out, nil
}
