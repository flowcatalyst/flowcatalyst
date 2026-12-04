//go:build integration

package clientlifecycle_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	appops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/application/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	clientops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/client/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/clientlifecycle"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

func TestMain(m *testing.M) { testpg.RunMain(m) }

// The platform's own use cases announce every change to a client's answer
// (docs/client-lifecycle-spec.md section 4.2), through the event sink, to the
// applications concerned only: a status change to every application with an
// entitlement row, an enabling or disabling to that application. A rename
// announces nothing. Each announcement raises the pair's revision, which the
// read then answers.
func TestUseCasesAnnounceToTheApplicationsConcerned(t *testing.T) {
	ctx := testpg.AnchorCtx()
	pool := testpg.Pool(t)
	uow := testpg.NewUoW(t)
	ec := testpg.TestEC()
	clients := client.NewRepository(pool)
	apps := application.NewRepository(pool)
	configs := application.NewClientConfigRepo(pool)
	reader := clientlifecycle.NewReader(pool)

	sfx := strings.ToLower(tsid.GenerateUntyped())[5:]
	appA, appB, appC := tsid.Generate(tsid.Application), tsid.Generate(tsid.Application), tsid.Generate(tsid.Application)
	codes := map[string]string{appA: "lfa" + sfx, appB: "lfb" + sfx, appC: "lfc" + sfx}
	for id, code := range codes {
		_, err := pool.Exec(ctx, `INSERT INTO app_applications (id, code, name) VALUES ($1, $2, $2)`, id, code)
		require.NoError(t, err)
	}
	created, err := usecaseop.Run(ctx, uow, clientops.CreateClient(clients),
		clientops.CreateCommand{Name: "Lifecycle", Identifier: "lfx" + sfx}, ec)
	require.NoError(t, err)
	clientID := created.ClientID
	// A is enabled for the client, B has a disabled row, C has none.
	for _, app := range []string{appA, appB} {
		_, err := usecaseop.Run(ctx, uow, appops.EnableApplicationForClient(apps, clients, configs),
			appops.EnableForClientCommand{ApplicationID: app, ClientID: clientID}, ec)
		require.NoError(t, err)
	}
	_, err = usecaseop.Run(ctx, uow, appops.DisableApplicationForClient(configs),
		appops.DisableForClientCommand{ApplicationID: appB, ClientID: clientID}, ec)
	require.NoError(t, err)

	announcedTo := func(causeID string) []string {
		rows, err := pool.Query(ctx, `SELECT audience_application_code FROM msg_events
			WHERE type = $1 AND causation_id = $2 ORDER BY audience_application_code`, clientlifecycle.ClientChangedType, causeID)
		require.NoError(t, err)
		defer rows.Close()
		out := []string{}
		for rows.Next() {
			var code string
			require.NoError(t, rows.Scan(&code))
			out = append(out, code)
		}
		require.NoError(t, rows.Err())
		return out
	}
	revision := func(app string) int64 {
		st, err := reader.One(ctx, ids.ApplicationID(app), ids.ClientID(clientID))
		require.NoError(t, err)
		require.NotNil(t, st)
		return st.Revision
	}

	suspended, err := usecaseop.Run(ctx, uow, clientops.SuspendClient(clients),
		clientops.SuspendCommand{ID: clientID, Reason: "unpaid"}, ec)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{codes[appA], codes[appB]}, announcedTo(suspended.EventID()),
		"a suspension is announced to every application with an entitlement row, enabled or not, and no other")
	st, err := reader.One(ctx, ids.ApplicationID(appA), ids.ClientID(clientID))
	require.NoError(t, err)
	assert.Equal(t, client.StatusSuspended, st.Status)
	revA, revB := revision(appA), revision(appB)

	disabled, err := usecaseop.Run(ctx, uow, appops.DisableApplicationForClient(configs),
		appops.DisableForClientCommand{ApplicationID: appA, ClientID: clientID}, ec)
	require.NoError(t, err)
	assert.Equal(t, []string{codes[appA]}, announcedTo(disabled.EventID()), "a disabling is announced to that application only")
	assert.Greater(t, revision(appA), revA)
	assert.Equal(t, revB, revision(appB))

	renamed, err := usecaseop.Run(ctx, uow, clientops.UpdateClient(clients),
		clientops.UpdateCommand{ID: clientID, Name: new("Renamed")}, ec)
	require.NoError(t, err)
	assert.Empty(t, announcedTo(renamed.EventID()), "a rename changes no answer")

	activated, err := usecaseop.Run(ctx, uow, clientops.ActivateClient(clients), clientops.ActivateCommand{ID: clientID}, ec)
	require.NoError(t, err)
	assert.Len(t, announcedTo(activated.EventID()), 2)

	revA = revision(appA)
	deleted, err := usecaseop.Run(ctx, uow, clientops.DeleteClient(clients), clientops.DeleteCommand{ID: clientID}, ec)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{codes[appA], codes[appB]}, announcedTo(deleted.EventID()),
		"a deletion is announced to the applications that had an entitlement row")
	gone, err := reader.One(ctx, ids.ApplicationID(appA), ids.ClientID(clientID))
	require.NoError(t, err)
	assert.Nil(t, gone, "a deleted client reads as absent")
	var after int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT revision FROM app_client_lifecycle_revisions
		WHERE application_id = $1 AND client_id = $2`, appA, clientID).Scan(&after))
	assert.Greater(t, after, revA, "the revision outlives the client and keeps rising")
}
