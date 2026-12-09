//go:build integration

package pages

import (
	"context"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/event"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/searchkey"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/platformsink"
	"github.com/flowcatalyst/flowcatalyst-go/internal/stream"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// keysPages builds the application, events and dispatch jobs pages over real
// repositories, wired the way the server wires them (wire_ui.go): the declared
// keys are read through the searchkey repository.
func keysPages(t *testing.T, pool *pgxpool.Pool) (*Applications, *Events, *DispatchJobs) {
	t.Helper()
	keys := searchkey.NewRepository(pool)
	apps := application.NewRepository(pool)
	uow := usecasepgx.New(pool, platformsink.New())
	appPage := &Applications{
		Apps: apps, Ops: ApplicationOps{Repo: apps, UoW: uow}, Keys: keys, KeyOps: SearchKeyOps{Repo: keys, UoW: uow}, Shell: shellForTest(),
	}
	evRepo, djRepo := event.NewRepository(pool), dispatchjob.NewRepository(pool)
	evPage := &Events{Events: evRepo, Clients: client.NewRepository(pool), Keys: evRepo, KeyDefs: keys, KeyApps: apps, Shell: shellForTest()}
	djPage := &DispatchJobs{Jobs: djRepo, Ops: DispatchJobOps{Repo: djRepo, UoW: uow}, Clients: client.NewRepository(pool), Keys: djRepo, KeyDefs: keys, KeyApps: apps, Shell: shellForTest()}
	return appPage, evPage, djPage
}

func okBody(t *testing.T, page mounter, ac *auth.AuthContext, q req) string {
	t.Helper()
	rec := serveMounted(t, ac, q, page)
	require.Equal(t, http.StatusOK, rec.Code, "%s %s: %s", q.method, q.target, rec.Body.String())
	return rec.Body.String()
}

// Declare and remove a key through the application page: the row is written, a
// second cache (another node's) sees it after the notification's reload, a
// caller without the permission sees no controls and its POST is refused, and a
// refusal of the use case shows in the section.
func TestApplicationKeysPageAgainstPostgres(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	appPage, _, _ := keysPages(t, pool)
	do := func(ac *auth.AuthContext, q req) *httptest.ResponseRecorder { return serveMounted(t, ac, q, appPage) }

	created := do(anchorAdmin(), req{method: http.MethodPost, target: "/ui/applications/new", datastar: true, form: url.Values{"type": {"APPLICATION"}, "code": {"uikeysapp"}, "name": {"UI keys app"}}})
	require.Equal(t, http.StatusOK, created.Code, created.Body.String())
	a, err := application.NewRepository(pool).FindByCode(ctx, "uikeysapp")
	require.NoError(t, err)
	require.NotNil(t, a)
	base := "/ui/applications/" + string(a.ID)

	other := searchkey.NewCache(pool, nil) // another node's cache
	declared := func(key string) bool {
		require.NoError(t, other.Reload(ctx))
		_, ok := other.Keys("uikeysapp")[key]
		return ok
	}
	assert.False(t, declared("order"))

	rec := do(anchorAdmin(), req{method: http.MethodPost, target: base + "/search-keys", datastar: true, form: url.Values{"key": {"order"}}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	mustContain(t, rec.Body.String(), `id="app-keys"`, "<code>order</code>")
	row, err := searchkey.NewRepository(pool).Find(ctx, "uikeysapp", "order")
	require.NoError(t, err)
	require.NotNil(t, row, "the key is written")
	assert.True(t, declared("order"), "a second cache sees it")
	mustContain(t, do(anchorAdmin(), req{target: base, datastar: true}).Body.String(), "<code>order</code>")

	// A second declaration of the same key is refused and shown in the section.
	dup := do(anchorAdmin(), req{method: http.MethodPost, target: base + "/search-keys", datastar: true, form: url.Values{"key": {"order"}}})
	mustContain(t, dup.Body.String(), "already searchable", `aria-invalid="true"`)

	viewer := connUser(appViewPerm)
	body := do(viewer, req{target: base, datastar: true}).Body.String()
	mustContain(t, body, "<code>order</code>")
	mustNotContain(t, body, "Add key", "/search-keys")
	assert.Equal(t, http.StatusForbidden, do(viewer, req{method: http.MethodPost, target: base + "/search-keys", form: url.Values{"key": {"sku"}}}).Code)
	assert.Equal(t, http.StatusForbidden, do(viewer, req{method: http.MethodPost, target: base + "/search-keys/" + hex.EncodeToString([]byte("order")) + "/remove", form: url.Values{}}).Code)
	got, err := searchkey.NewRepository(pool).Find(ctx, "uikeysapp", "sku")
	require.NoError(t, err)
	assert.Nil(t, got, "the refused POST wrote nothing")
	assert.True(t, declared("order"), "the refused remove removed nothing")

	rec = do(anchorAdmin(), req{method: http.MethodPost, target: base + "/search-keys/" + hex.EncodeToString([]byte("order")) + "/remove", datastar: true, form: url.Values{}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	mustContain(t, rec.Body.String(), "No keys are declared")
	assert.False(t, declared("order"), "a second cache sees the removal")
}

// End to end: declare a key through the application page, project an event and a
// job that carry it, and search on each page through the mounted route. The
// record of the client searched is listed; another client's record with the same
// value is not; a client outside the caller's scope is refused.
func TestKeySearchPagesEndToEndAgainstPostgres(t *testing.T) {
	ctx := context.Background()
	pool := testpg.ScratchDB(t, "ui_key_search")
	appPage, evPage, djPage := keysPages(t, pool)

	require.Equal(t, http.StatusOK, serveMounted(t, anchorAdmin(), req{
		method: http.MethodPost, target: "/ui/applications/new", datastar: true,
		form: url.Values{"type": {"APPLICATION"}, "code": {"acme"}, "name": {"Acme"}},
	}, appPage).Code)
	a, err := application.NewRepository(pool).FindByCode(ctx, "acme")
	require.NoError(t, err)
	require.NotNil(t, a)
	declare := serveMounted(t, anchorAdmin(), req{method: http.MethodPost, target: "/ui/applications/" + string(a.ID) + "/search-keys", datastar: true, form: url.Values{"key": {"order"}}}, appPage)
	require.Equal(t, http.StatusOK, declare.Code, declare.Body.String())

	cache := searchkey.NewCache(pool, nil)
	require.NoError(t, cache.Reload(ctx))
	clientA, clientB := "clt_uikeysaaaaa01", "clt_uikeysbbbbb01"
	for _, e := range []struct{ id, client, value string }{
		{"0UIKEYEV0001", clientA, "A-1001"}, {"0UIKEYEV0002", clientB, "A-1001"}, {"0UIKEYEV0003", clientA, "A-2002"},
	} {
		_, err := pool.Exec(ctx, `INSERT INTO msg_events (id, type, source, time, client_id, context_data, created_at)
			VALUES ($1, 'acme:shop:order:placed', 'test://ui-keys', now(), $2, $3::jsonb, now())`, e.id, e.client, `[{"key":"order","value":"`+e.value+`"}]`)
		require.NoError(t, err)
	}
	for _, j := range []struct{ id, client, value string }{
		{"0UIKEYJB0001", clientA, "A-1001"}, {"0UIKEYJB0002", clientB, "A-1001"}, {"0UIKEYJB0003", clientA, "A-2002"},
	} {
		_, err := pool.Exec(ctx, `INSERT INTO msg_dispatch_jobs (id, code, target_url, status, client_id, metadata, created_at, updated_at)
			VALUES ($1, 'acme:shop:order:sync', 'http://x', 'PENDING', $2, $3::jsonb, now(), now())`, j.id, j.client, `[{"key":"order","value":"`+j.value+`"}]`)
		require.NoError(t, err)
	}
	cfg := stream.DefaultProjectorConfig()
	for {
		n, err := stream.NewEventProjection(pool).UseSearchKeys(cache).Projector(cfg).Step(ctx, 100)
		require.NoError(t, err)
		if n == 0 {
			break
		}
	}
	for {
		n, err := stream.NewDispatchJobProjection(pool).UseSearchKeys(cache).Projector(cfg).Step(ctx, 100)
		require.NoError(t, err)
		if n == 0 {
			break
		}
	}

	search := func(path, client string) string {
		return path + "?view=key&client=" + client + "&key=order&value=A-1001"
	}
	t.Run("events", func(t *testing.T) {
		body := okBody(t, evPage, anchorAdmin(), req{target: search("/ui/events", clientA)})
		mustContain(t, body, `href="/ui/events/0UIKEYEV0001"`, ">order (acme)<")
		mustNotContain(t, body, "0UIKEYEV0002", "0UIKEYEV0003", keyCapText)
		other := okBody(t, evPage, anchorAdmin(), req{target: search("/ui/events", clientB)})
		mustContain(t, other, `href="/ui/events/0UIKEYEV0002"`)
		mustNotContain(t, other, "0UIKEYEV0001")
		none := okBody(t, evPage, anchorAdmin(), req{target: "/ui/events?view=key&client=" + clientA + "&key=order&value=nope"})
		mustContain(t, none, "No events found for this key and value")
		mustContain(t, okBody(t, evPage, anchorAdmin(), req{target: "/ui/events/0UIKEYEV0001", datastar: true}), "acme:shop:order:placed")

		scoped := clientUser(evViewPermTest, clientA)
		assert.Equal(t, http.StatusForbidden, serveMounted(t, scoped, req{target: search("/ui/events", clientB)}, evPage).Code, "a client outside the caller's scope")
		mustContain(t, okBody(t, evPage, scoped, req{target: search("/ui/events", clientA)}), "0UIKEYEV0001")
	})
	t.Run("dispatch jobs", func(t *testing.T) {
		body := okBody(t, djPage, anchorAdmin(), req{target: search("/ui/dispatch-jobs", clientA)})
		mustContain(t, body, `href="/ui/dispatch-jobs/0UIKEYJB0001"`, ">order (acme)<")
		mustNotContain(t, body, "0UIKEYJB0002", "0UIKEYJB0003", keyCapText)
		other := okBody(t, djPage, anchorAdmin(), req{target: search("/ui/dispatch-jobs", clientB)})
		mustContain(t, other, "0UIKEYJB0002")
		mustNotContain(t, other, "0UIKEYJB0001")
		mustContain(t, okBody(t, djPage, anchorAdmin(), req{target: "/ui/dispatch-jobs/0UIKEYJB0001", datastar: true}), "0UIKEYJB0001")

		scoped := clientUser(djViewPerm, clientA)
		assert.Equal(t, http.StatusForbidden, serveMounted(t, scoped, req{target: search("/ui/dispatch-jobs", clientB)}, djPage).Code)
		mustContain(t, okBody(t, djPage, scoped, req{target: search("/ui/dispatch-jobs", clientA)}), "0UIKEYJB0001")
	})
}
