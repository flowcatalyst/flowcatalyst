package fieldidentity

import (
	"context"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// The three field revocations (platform:iam:field-worker:suspended,
// field-device:revoked, field-session:revoked) are addressed
// (docs/client-lifecycle-spec.md section 4.5, decision D11): the platform's
// sink writes the event once as the record, unaddressed, which only console
// subscriptions and the platform's own receive, and once more for each
// application the revocation concerns, addressed to it. An application's
// subscription receives only its own copy, so an application learns nothing
// of a worker or a device it does not serve.

// revocationTarget names what a revocation is about. Any field may be empty.
type revocationTarget struct {
	WorkerID string
	DeviceID string
	// FamilyID is one login family (a refresh-token reuse).
	FamilyID string
	// ApplicationIDs are applications named outright (an application grant
	// revoked; the applications of the sessions an unlock key's end ended).
	ApplicationIDs []string
}

// revocationAudience returns the codes of the applications a revocation
// concerns, in code order: those the worker is granted and those of the
// worker's live sessions (its own, and those it holds open as an actor);
// those the device is enrolled for and those of its live sessions; the
// family's application; and the applications named. It must run before the
// operation revokes the sessions (the live ones are read), inside the
// operation's transaction, after the worker's and the device's locks.
func (o *Ops) revocationAudience(ctx context.Context, s *usecasepgx.TxScopedUnitOfWork, t revocationTarget) ([]string, error) {
	named := t.ApplicationIDs
	if named == nil {
		named = []string{}
	}
	var codes []string
	err := s.WithTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT a.code FROM app_applications a WHERE a.id IN (
			    SELECT application_id FROM field_identity_apps WHERE identity_id = $1
			    UNION SELECT application_id FROM field_sessions WHERE identity_id = $1 AND revoked_at IS NULL
			    UNION SELECT application_id FROM field_sessions WHERE actor_id = $1 AND revoked_at IS NULL
			    UNION SELECT application_id FROM field_device_apps WHERE device_id = $2
			    UNION SELECT application_id FROM field_sessions WHERE device_id = $2 AND revoked_at IS NULL
			    UNION SELECT application_id FROM field_sessions WHERE family_id = $3
			    UNION SELECT unnest($4::text[]))
			ORDER BY a.code`, t.WorkerID, t.DeviceID, t.FamilyID, named)
		if err != nil {
			return err
		}
		codes, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if err != nil {
		return nil, repoErr("revocation_audience", err)
	}
	return codes, nil
}

// newRevocation is [NewEvent] for one of the three revocations, with the codes
// of the applications it is addressed to.
func newRevocation(ec usecase.ExecutionContext, eventType, aggregate, id string, data map[string]any, audience []string) Event {
	e := NewEvent(ec, eventType, aggregate, id, data)
	e.copiesFor = slices.Clone(audience)
	if e.copiesFor == nil {
		e.copiesFor = []string{}
	}
	return e
}

// AudienceApplicationCode is the application an addressed copy is delivered
// to; empty for every other event (platformsink writes it to
// msg_events.audience_application_code).
func (e Event) AudienceApplicationCode() string { return e.audience }

// AddressedCopies returns one copy of a revocation for each application it
// concerns, each addressed to its application: the same type, data, subject
// and message group, its own id, and the revocation as its causation. The
// platform's sink writes them after the event, in its transaction. Nil for
// every other event and for a copy.
func (e Event) AddressedCopies() []usecase.DomainEvent {
	if len(e.copiesFor) == 0 {
		return nil
	}
	ec := usecase.ExecutionContext{
		CorrelationID: e.Metadata.CorrelationID,
		CausationID:   e.Metadata.EventID,
		PrincipalID:   e.Metadata.PrincipalID,
		ExecutionID:   e.Metadata.ExecutionID,
	}
	out := make([]usecase.DomainEvent, 0, len(e.copiesFor))
	for _, code := range e.copiesFor {
		c := e
		c.copiesFor = nil
		c.audience = code
		c.Metadata = usecase.NewEventMetadata(ec, e.Type, EventSource, e.Subject())
		c.Metadata.OccurredAt = e.Metadata.OccurredAt
		out = append(out, c)
	}
	return out
}
