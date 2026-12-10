//go:build integration

package operations_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/connection"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/connection/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// Every status change from every status (owner's ruling 2026-12-10): pause
// and disable work from anywhere; activate refuses a DISABLED connection and
// enable a PAUSED one, each naming the other route; each emits its own event.
func TestConnectionStatusChanges_EveryStatus(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := testpg.Pool(t)
	repo := connection.NewRepository(pool)
	uow := testpg.NewUoW(t)

	type change struct {
		name string
		run  func(id string) (string, error) // the event type emitted
	}
	changes := []change{
		{"pause", func(id string) (string, error) {
			e, err := runAuthorized(uow, operations.PauseConnection(repo), operations.PauseCommand{ID: id})
			return e.EventType(), err
		}},
		{"activate", func(id string) (string, error) {
			e, err := runAuthorized(uow, operations.ActivateConnection(repo), operations.ActivateCommand{ID: id})
			return e.EventType(), err
		}},
		{"disable", func(id string) (string, error) {
			e, err := runAuthorized(uow, operations.DisableConnection(repo), operations.DisableCommand{ID: id})
			return e.EventType(), err
		}},
		{"enable", func(id string) (string, error) {
			e, err := runAuthorized(uow, operations.EnableConnection(repo), operations.EnableCommand{ID: id})
			return e.EventType(), err
		}},
	}
	type want struct {
		status  connection.Status // after; "" = refused
		event   string
		refusal string
	}
	A, P, D := connection.StatusActive, connection.StatusPaused, connection.StatusDisabled
	table := map[string]map[connection.Status]want{
		"pause": {
			A: {P, operations.ConnectionPausedType, ""},
			P: {P, operations.ConnectionPausedType, ""},
			D: {P, operations.ConnectionPausedType, ""},
		},
		"activate": {
			A: {A, operations.ConnectionActivatedType, ""},
			P: {A, operations.ConnectionActivatedType, ""},
			D: {"", "", operations.ConnectionDisabledCode},
		},
		"disable": {
			A: {D, operations.ConnectionDisabledType, ""},
			P: {D, operations.ConnectionDisabledType, ""},
			D: {D, operations.ConnectionDisabledType, ""},
		},
		"enable": {
			A: {A, operations.ConnectionEnabledType, ""},
			P: {"", "", operations.ConnectionPausedCode},
			D: {A, operations.ConnectionEnabledType, ""},
		},
	}
	for _, ch := range changes {
		for _, from := range []connection.Status{A, P, D} {
			w := table[ch.name][from]
			t.Run(fmt.Sprintf("%s from %s", ch.name, from), func(t *testing.T) {
				seeded := mustCreate(t, pool, uow, strings.ToLower(fmt.Sprintf("connst-%s-%s", ch.name, from)), "Status")
				_, err := pool.Exec(ctx, `UPDATE msg_connections SET status = $2 WHERE id = $1`, seeded.ConnectionID, string(from))
				require.NoError(t, err)

				typ, err := ch.run(seeded.ConnectionID)
				got, ferr := repo.FindByID(ctx, seeded.ConnectionID)
				require.NoError(t, ferr)
				require.NotNil(t, got)
				if w.refusal != "" {
					testpg.RequireUsecaseError(t, err, usecase.KindBusinessRule, w.refusal)
					assert.Equal(t, from, got.Status, "a refusal changes nothing")
					return
				}
				require.NoError(t, err)
				assert.Equal(t, w.event, typ)
				assert.Equal(t, w.status, got.Status)
			})
		}
	}
}

// RefuseDisabled refuses a new direct job only on a DISABLED connection; a
// PAUSED one takes the job and holds it.
func TestRefuseDisabled(t *testing.T) {
	t.Parallel()
	for _, s := range []connection.Status{connection.StatusActive, connection.StatusPaused} {
		assert.NoError(t, operations.RefuseDisabled(&connection.Connection{Code: "c", Status: s}), s)
	}
	err := operations.RefuseDisabled(&connection.Connection{Code: "c", Status: connection.StatusDisabled})
	testpg.RequireUsecaseError(t, err, usecase.KindConflict, operations.ConnectionDisabledCode)
}

// The update route's status field takes DISABLED too, and still refuses
// anything else.
func TestUpdateConnection_StatusDisabled(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := testpg.Pool(t)
	repo := connection.NewRepository(pool)
	uow := testpg.NewUoW(t)
	seeded := mustCreate(t, pool, uow, "connst-update-disabled", "Update")

	disabled, bogus := "DISABLED", "OFF"
	_, err := runAuthorized(uow, operations.UpdateConnection(repo, nil, accts(t)),
		operations.UpdateCommand{ID: seeded.ConnectionID, Name: "Update", Status: &disabled})
	require.NoError(t, err)
	got, err := repo.FindByID(ctx, seeded.ConnectionID)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, connection.StatusDisabled, got.Status)

	_, err = runAuthorized(uow, operations.UpdateConnection(repo, nil, accts(t)),
		operations.UpdateCommand{ID: seeded.ConnectionID, Name: "Update", Status: &bogus})
	testpg.RequireUsecaseError(t, err, usecase.KindValidation, "INVALID_STATUS")
}
