// Package clientlifecycle is the platform's half of the framework's client
// lifecycle (docs/client-lifecycle-spec.md): the answer an application reads
// about the clients it has an entitlement row for, the revision every change
// to that answer raises, and the announcement addressed to the application
// concerned.
package clientlifecycle

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
)

// State is what the platform says about one client to one application
// (section 3.1). It holds no name, no status reason and no note.
type State struct {
	ClientID   ids.ClientID
	Identifier string
	Status     client.Status
	// Enabled: the application is enabled for the client.
	Enabled bool
	// EntitledAt is when the entitlement row was created.
	EntitledAt time.Time
	// Offboarding is the pair's offboarding that is open or claimed; nil when
	// there is none (or it is cancelled or reported).
	Offboarding *StateOffboarding
	// Revision rises with every change to any member above (section 3.2); 0
	// for a pair whose answer has not changed since the revisions began.
	Revision int64
}

// StateOffboarding is the open offboarding of a pair, as the answer gives it.
type StateOffboarding struct {
	ID           string
	AnnouncedAt  time.Time
	OffboardDate time.Time
	// ClaimedAt is set once the application has claimed it.
	ClaimedAt *time.Time
}

func offboardingOfState(id *string, announcedAt, offboardDate, claimedAt *time.Time) *StateOffboarding {
	if id == nil || announcedAt == nil || offboardDate == nil {
		return nil
	}
	return &StateOffboarding{ID: *id, AnnouncedAt: announcedAt.UTC(), OffboardDate: offboardDate.UTC(), ClaimedAt: utcPtr(claimedAt)}
}

// Reader reads the answer.
type Reader struct{ q *dbq.Queries }

// NewReader wires the reader.
func NewReader(pool *pgxpool.Pool) *Reader { return &Reader{q: dbq.New(pool)} }

// List is every client that has an entitlement row for the application and
// still exists, ordered by client id.
func (r *Reader) List(ctx context.Context, applicationID ids.ApplicationID) ([]State, error) {
	rows, err := r.q.ClientStatesForApplication(ctx, applicationID)
	if err != nil {
		return nil, err
	}
	out := make([]State, 0, len(rows))
	for _, row := range rows {
		s, err := stateOf(row.ClientID, row.Identifier, row.Status, row.Enabled, row.EntitledAt, row.Revision)
		if err != nil {
			return nil, err
		}
		s.Offboarding = offboardingOfState(row.OffboardingID, row.OffboardingAnnouncedAt, row.OffboardingDate, row.OffboardingClaimedAt)
		out = append(out, s)
	}
	return out, nil
}

// One is one client's answer to the application; nil when the client has no
// entitlement row for it or no longer exists.
func (r *Reader) One(ctx context.Context, applicationID ids.ApplicationID, clientID ids.ClientID) (*State, error) {
	rows, err := r.q.ClientStateForApplication(ctx, dbq.ClientStateForApplicationParams{
		ApplicationID: applicationID, ClientID: clientID,
	})
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	row := rows[0]
	s, err := stateOf(row.ClientID, row.Identifier, row.Status, row.Enabled, row.EntitledAt, row.Revision)
	if err != nil {
		return nil, err
	}
	s.Offboarding = offboardingOfState(row.OffboardingID, row.OffboardingAnnouncedAt, row.OffboardingDate, row.OffboardingClaimedAt)
	return &s, nil
}

func stateOf(id ids.ClientID, identifier, status string, enabled bool, entitledAt time.Time, revision int64) (State, error) {
	st, ok := client.ParseStatus(status)
	if !ok {
		// A loud read error, never a status guessed (X-06).
		return State{}, fmt.Errorf("client %s has an unknown status %q", id, status)
	}
	return State{
		ClientID:   id,
		Identifier: identifier,
		Status:     st,
		Enabled:    enabled,
		EntitledAt: entitledAt.UTC(),
		Revision:   revision,
	}, nil
}
