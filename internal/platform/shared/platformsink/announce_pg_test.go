//go:build integration

package platformsink_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/clientlifecycle"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/payloadstore"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/payloadstore/payloadtest"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/platformsink"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// concernEvent is a domain event that concerns a client's answer to the
// applications it names.
type concernEvent struct {
	id       string
	clientID string
	apps     []string
}

func (e concernEvent) EventID() string     { return e.id }
func (concernEvent) EventType() string     { return "platform:test:sink-concern:changed" }
func (concernEvent) SpecVersion() string   { return "1.0" }
func (concernEvent) Source() string        { return "platform:test" }
func (e concernEvent) Subject() string     { return "platform.client." + e.clientID }
func (concernEvent) Time() time.Time       { return time.Now().UTC() }
func (concernEvent) PrincipalID() string   { return "prn_sinkconcern" }
func (concernEvent) CorrelationID() string { return "cor_sinkconcern" }
func (concernEvent) CausationID() string   { return "" }
func (concernEvent) ExecutionID() string   { return "" }
func (concernEvent) MessageGroup() string  { return "" }
func (e concernEvent) ToDataJSON() ([]byte, error) {
	return []byte(`{"clientId":"` + e.clientID + `"}`), nil
}

func (e concernEvent) LifecycleConcern() clientlifecycle.Concerned {
	return clientlifecycle.Concerned{ClientID: e.clientID, ApplicationIDs: e.apps}
}

// The sink announces an event that concerns a client's answer, in the same
// transaction, in both shapes an event row is written in: the revision of each
// pair rises and one platform:lifecycle:client:changed is written per
// application that exists, addressed to it, naming the client only; a rollback
// leaves neither.
func TestWriteEvent_AnnouncesAClientLifecycleConcern(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	sfx := strings.ToLower(tsid.GenerateUntyped())[5:]
	appA, appB := tsid.Generate(tsid.Application), tsid.Generate(tsid.Application)
	for _, a := range [][2]string{{appA, "sca" + sfx}, {appB, "scb" + sfx}} {
		_, err := pool.Exec(ctx, `INSERT INTO app_applications (id, code, name) VALUES ($1, $2, $2)`, a[0], a[1])
		require.NoError(t, err)
	}
	store := payloadtest.NewCountingStore()
	svc := payloadtest.WritingService(t, store, func(c *payloadstore.Config) { c.InlineMaxBytes = 8192; c.MaxBytes = 16384 })
	shapes := map[string]*usecasepgx.UnitOfWork{
		"legacy":    usecasepgx.New(pool, platformsink.New()),
		"new shape": usecasepgx.New(pool, platformsink.New().UsePayloads(svc)),
	}

	write := func(t *testing.T, uow *usecasepgx.UnitOfWork, ev concernEvent, rollback bool) error {
		t.Helper()
		res := usecasepgx.Run(ctx, uow, func(s *usecasepgx.TxScopedUnitOfWork) usecase.Result[concernEvent] {
			r := usecasepgx.EmitEventScoped(ctx, s, ev, sinkCommand{Note: "x"})
			if !usecase.IsSuccess(r) || !rollback {
				return r
			}
			return usecase.Failure[concernEvent](usecase.Internal("LATER_STEP", "a later step failed", nil))
		})
		_, err := usecase.Into(res)
		return err
	}
	revision := func(app, client string) int64 {
		var r int64
		err := pool.QueryRow(ctx, `SELECT COALESCE((SELECT revision FROM app_client_lifecycle_revisions
			WHERE application_id = $1 AND client_id = $2), 0)`, app, client).Scan(&r)
		require.NoError(t, err)
		return r
	}
	type announcement struct {
		audience, group, data, causation, correlation string
		clientID                                      *string
	}
	announcements := func(cause string) []announcement {
		rows, err := pool.Query(ctx, `
			SELECT e.audience_application_code, e.message_group,
			       COALESCE(e.data::text, p.data::text), e.causation_id, e.correlation_id, e.client_id
			  FROM msg_events e
			  LEFT JOIN msg_payloads p ON p.id = e.payload_id AND p.created_at = e.created_at
			 WHERE e.type = $1 AND e.causation_id = $2
			 ORDER BY e.audience_application_code`, clientlifecycle.ClientChangedType, cause)
		require.NoError(t, err)
		defer rows.Close()
		var out []announcement
		for rows.Next() {
			var a announcement
			require.NoError(t, rows.Scan(&a.audience, &a.group, &a.data, &a.causation, &a.correlation, &a.clientID))
			out = append(out, a)
		}
		require.NoError(t, rows.Err())
		return out
	}

	for name, uow := range shapes {
		t.Run(name, func(t *testing.T) {
			clientID := tsid.Generate(tsid.Client)
			ev := concernEvent{id: tsid.GenerateUntyped(), clientID: clientID, apps: []string{appA, appB, "app_doesnotexist"}}
			require.NoError(t, write(t, uow, ev, false))

			got := announcements(ev.id)
			require.Len(t, got, 2, "one per application that exists")
			assert.Equal(t, []string{"sca" + sfx, "scb" + sfx}, []string{got[0].audience, got[1].audience})
			for _, a := range got {
				assert.Equal(t, "platform:client-lifecycle:"+clientID, a.group)
				var data map[string]any
				require.NoError(t, json.Unmarshal([]byte(a.data), &data))
				assert.Equal(t, map[string]any{"clientId": clientID}, data, "the client's id and nothing else")
				assert.Equal(t, "cor_sinkconcern", a.correlation, "continues the cause's correlation")
				assert.Nil(t, a.clientID, "a platform event: no client")
			}
			first := revision(appA, clientID)
			assert.Positive(t, first)
			assert.Positive(t, revision(appB, clientID))

			again := concernEvent{id: tsid.GenerateUntyped(), clientID: clientID, apps: []string{appA}}
			require.NoError(t, write(t, uow, again, false))
			assert.Greater(t, revision(appA, clientID), first, "every change raises the pair's revision")
			assert.Len(t, announcements(again.id), 1)

			before := revision(appA, clientID)
			rolled := concernEvent{id: tsid.GenerateUntyped(), clientID: clientID, apps: []string{appA}}
			require.Error(t, write(t, uow, rolled, true))
			assert.Equal(t, before, revision(appA, clientID), "a rollback leaves the revision")
			assert.Empty(t, announcements(rolled.id), "and writes no announcement")
		})
	}
}
