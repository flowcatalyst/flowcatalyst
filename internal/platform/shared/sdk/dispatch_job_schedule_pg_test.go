//go:build integration

package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob/processing"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
)

// scheduleItem is a minimal ingest item with extra JSON members appended.
func scheduleItem(code, extra string) string {
	return `{"code":"` + code + `","targetUrl":"https://target.test/hook","payload":"{}","serviceAccountId":"sac_schedule0001"` + extra + `}`
}

// scheduledFor and expiresAt are stored on the job (singular and batch); a
// malformed timestamp, or an expiresAt not after scheduledFor, is a 400.
func TestDispatchJobScheduleAndExpiryAreStored(t *testing.T) {
	f := newJobFixture(t)
	code := f.app + ":sched:job:created"
	at := time.Now().UTC().Add(time.Hour).Truncate(time.Millisecond)
	until := at.Add(30 * time.Minute)
	extra := fmt.Sprintf(`,"scheduledFor":%q,"expiresAt":%q`, at.Format(time.RFC3339Nano), until.Format(time.RFC3339Nano))

	status, body := f.post(t, "anchor", "/api/dispatch-jobs", scheduleItem(code, extra))
	require.Equal(t, http.StatusCreated, status, body)
	var created CreatedResponse
	require.NoError(t, json.Unmarshal([]byte(body), &created))
	ids := append([]string{created.ID}, f.batchIDs(t, "anchor", scheduleItem(code, extra))...)
	for _, id := range ids {
		j, err := f.repo.FindByID(context.Background(), id)
		require.NoError(t, err)
		require.NotNil(t, j.ScheduledFor, id)
		require.NotNil(t, j.ExpiresAt, id)
		assert.True(t, j.ScheduledFor.Equal(at), "scheduled_for %v, want %v", j.ScheduledFor, at)
		assert.True(t, j.ExpiresAt.Equal(until), "expires_at %v, want %v", j.ExpiresAt, until)
	}

	// A zone offset is accepted and stored as the same instant.
	status, body = f.post(t, "anchor", "/api/dispatch-jobs",
		scheduleItem(code, `,"scheduledFor":"2030-01-01T12:00:00+02:00"`))
	require.Equal(t, http.StatusCreated, status, body)
	require.NoError(t, json.Unmarshal([]byte(body), &created))
	j, err := f.repo.FindByID(context.Background(), created.ID)
	require.NoError(t, err)
	assert.True(t, j.ScheduledFor.Equal(time.Date(2030, 1, 1, 10, 0, 0, 0, time.UTC)))
	assert.Nil(t, j.ExpiresAt)

	for name, extra := range map[string]string{
		"malformed scheduledFor":    `,"scheduledFor":"tomorrow"`,
		"malformed expiresAt":       `,"expiresAt":"2030-01-01 12:00"`,
		"expiresAt == scheduledFor": `,"scheduledFor":"2030-01-01T12:00:00Z","expiresAt":"2030-01-01T12:00:00Z"`,
		"expiresAt before":          `,"scheduledFor":"2030-01-01T12:00:00Z","expiresAt":"2030-01-01T11:00:00Z"`,
	} {
		status, body := f.post(t, "anchor", "/api/dispatch-jobs", scheduleItem(code, extra))
		assert.Equal(t, http.StatusBadRequest, status, "%s: %s", name, body)
		assert.Contains(t, body, "VALIDATION", name)
		status, body = f.post(t, "anchor", "/api/dispatch-jobs/batch", `{"items":[`+scheduleItem(code, extra)+`]}`)
		assert.Equal(t, http.StatusBadRequest, status, "%s (batch): %s", name, body)
	}
}

// A job scheduled in the future is not claimed until it is due.
func TestDispatchJobScheduledForIsNotClaimedEarly(t *testing.T) {
	f := newJobFixture(t)
	code := f.app + ":sched:job:delayed"
	later := time.Now().UTC().Add(time.Hour).Format(time.RFC3339Nano)
	id := f.batchIDs(t, "anchor", scheduleItem(code, fmt.Sprintf(`,"scheduledFor":%q`, later)))[0]

	claimed := func() bool {
		jobs, err := f.repo.Lifecycle().ClaimPending(context.Background(), 100_000, nil, nil, nil, nil, nil)
		require.NoError(t, err)
		return slices.ContainsFunc(jobs, func(c dispatchjob.ClaimedJob) bool { return c.ID == id })
	}
	assert.False(t, claimed(), "a job scheduled an hour ahead was claimed")

	_, err := f.pool.Exec(context.Background(), `UPDATE msg_dispatch_jobs SET scheduled_for = NOW() - interval '1 second' WHERE id = $1`, id)
	require.NoError(t, err)
	assert.True(t, claimed(), "a due job was not claimed")
}

// A job past its expiresAt is settled EXPIRED by delivery, nothing sent.
func TestDispatchJobExpiresAtIsHonouredAtDelivery(t *testing.T) {
	f := newJobFixture(t)
	hits := 0
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { hits++ }))
	t.Cleanup(target.Close)
	past := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339Nano)
	id := f.batchIDs(t, "anchor", scheduleItem(f.app+":sched:job:stale", fmt.Sprintf(`,"expiresAt":%q`, past)))[0]

	r := chi.NewRouter()
	processing.New(f.repo, nil).Mount(r)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	body, _ := json.Marshal(map[string]string{"messageId": id})
	resp, err := http.Post(srv.URL+"/api/dispatch/process", "application/json", bytes.NewReader(body))
	require.NoError(t, err)
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode, string(raw))
	assert.Contains(t, string(raw), "expired")

	j, err := f.repo.FindByID(context.Background(), id)
	require.NoError(t, err)
	assert.Equal(t, common.DispatchExpired, j.Status)
	assert.Zero(t, hits)
}

// dispatchPoolCode resolves to the job's client's pool of that code, else the
// platform-wide one; an explicit dispatchPoolId wins; an unknown code is 400
// and an archived pool still 409.
func TestDispatchJobPoolCodeResolution(t *testing.T) {
	f := newJobFixture(t)
	sfx := strings.ToLower(tsid.GenerateUntyped())
	insertPool := func(code string, clientID *string, status string) string {
		id := tsid.Generate(tsid.DispatchPool)
		_, err := f.pool.Exec(context.Background(),
			`INSERT INTO msg_dispatch_pools (id, code, name, status, client_id) VALUES ($1, $2, $2, $3, $4)`, id, code, status, clientID)
		require.NoError(t, err)
		return id
	}
	shared := "pool-" + sfx
	global := insertPool(shared, nil, "ACTIVE")
	forA := insertPool(shared, &f.aID, "ACTIVE")
	onlyGlobal := insertPool("glob-"+sfx, nil, "ACTIVE")
	explicit := insertPool("expl-"+sfx, nil, "ACTIVE")
	insertPool("arch-"+sfx, nil, "ARCHIVED")

	code := f.app + ":pool:job:created"
	withClient := func(extra string) string { return scheduleItem(code, `,"clientId":"`+f.aID+`"`+extra) }
	ids := f.batchIDs(t, "anchor",
		withClient(`,"dispatchPoolCode":"`+shared+`"`),                                 // client A's own
		scheduleItem(code, `,"clientId":"`+f.bID+`","dispatchPoolCode":"`+shared+`"`),  // B has none: global
		withClient(`,"dispatchPoolCode":"glob-`+sfx+`"`),                               // A has none: global
		withClient(`,"dispatchPoolCode":"`+shared+`","dispatchPoolId":"`+explicit+`"`), // the id wins
		scheduleItem(code, `,"dispatchPoolCode":"`+shared+`"`),                         // no client: global
	)
	want := []string{forA, global, onlyGlobal, explicit, global}
	for i, id := range ids {
		j, err := f.repo.FindByID(context.Background(), id)
		require.NoError(t, err)
		require.NotNil(t, j.DispatchPoolID, "item %d", i)
		assert.Equal(t, want[i], *j.DispatchPoolID, "item %d", i)
	}

	status, body := f.post(t, "anchor", "/api/dispatch-jobs", withClient(`,"dispatchPoolCode":"nope-`+sfx+`"`))
	assert.Equal(t, http.StatusBadRequest, status, body)
	assert.Contains(t, body, "DISPATCH_POOL_NOT_FOUND")
	status, body = f.post(t, "anchor", "/api/dispatch-jobs/batch", `{"items":[`+withClient(`,"dispatchPoolCode":"arch-`+sfx+`"`)+`]}`)
	assert.Equal(t, http.StatusConflict, status, body)
	assert.Contains(t, body, "POOL_ARCHIVED")
}

// connectionCode resolves most specific first within the job's scope; an
// explicit connectionId wins; scope and subscription rules still apply.
func TestDispatchJobConnectionCodeResolution(t *testing.T) {
	f := newJobFixture(t)
	sfx := strings.ToLower(tsid.GenerateUntyped())
	name := "multi-" + sfx
	appA := insertConnection(t, f.pool, name, &f.app, &f.aID)
	appGlobal := insertConnection(t, f.pool, name, &f.app, nil)
	sharedA := insertConnection(t, f.pool, name, nil, &f.aID)
	sharedOnly := insertConnection(t, f.pool, "sharedonly-"+sfx, nil, nil)
	insertConnection(t, f.pool, "foreign-"+sfx, &f.otherApp, nil)
	code := f.app + ":conn:job:created"
	item := func(client, extra string) string {
		if client != "" {
			extra = `,"clientId":"` + client + `"` + extra
		}
		return scheduleItem(code, extra)
	}
	ids := f.batchIDs(t, "anchor",
		item(f.aID, `,"connectionCode":"`+name+`"`),                            // app + client A
		item(f.bID, `,"connectionCode":"`+name+`"`),                            // B: app's global one
		item("", `,"connectionCode":"`+name+`"`),                               // no client: app's global one
		item(f.aID, `,"connectionCode":"sharedonly-`+sfx+`"`),                  // only a shared global one
		item(f.aID, `,"connectionCode":"`+name+`","connectionId":"`+f.own+`"`), // the id wins
	)
	want := []string{appA, appGlobal, appGlobal, sharedOnly, f.own}
	for i, id := range ids {
		j, err := f.repo.FindByID(context.Background(), id)
		require.NoError(t, err)
		require.NotNil(t, j.ConnectionID, "item %d", i)
		assert.Equal(t, want[i], *j.ConnectionID, "item %d", i)
	}
	_ = sharedA // client A's shared one loses to the application's own connections

	// another application's connection is never resolved by code
	status, body := f.post(t, "anchor", "/api/dispatch-jobs", item("", `,"connectionCode":"foreign-`+sfx+`"`))
	assert.Equal(t, http.StatusBadRequest, status, body)
	assert.Contains(t, body, "CONNECTION_NOT_FOUND")
	status, body = f.post(t, "anchor", "/api/dispatch-jobs/batch", `{"items":[`+item(f.aID, `,"connectionCode":"nope-`+sfx+`"`)+`]}`)
	assert.Equal(t, http.StatusBadRequest, status, body)
	assert.Contains(t, body, "CONNECTION_NOT_FOUND")
	// a subscription's job resolved to a connection other than the subscription's: CONNECTION_MISMATCH
	status, body = f.post(t, "anchor", "/api/dispatch-jobs", item(f.aID, `,"subscriptionId":"`+f.sub+`","connectionCode":"`+name+`"`))
	assert.Equal(t, http.StatusBadRequest, status, body)
	assert.Contains(t, body, "CONNECTION_MISMATCH")
}
