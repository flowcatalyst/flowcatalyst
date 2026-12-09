//go:build integration

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatch"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/searchkey"
	skops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/searchkey/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/go-sdk/tsid"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// skSyncPlatform serves the whole platform router over a real HTTP server and
// returns a function that creates an application with its own service account
// and mints that account's access token (confined to its own application).
func skSyncPlatform(t *testing.T) (srv *httptest.Server, pool *pgxpool.Pool, newApp func(code string) string) {
	t.Helper()
	ctx := context.Background()
	pool = testpg.Pool(t)
	keyPath, err := EnsureSigningKeyFile(filepath.Join(t.TempDir(), "jwt.pem"))
	require.NoError(t, err)
	cfg := EnvCfg{
		JWTIssuer: "https://platform.example.com", JWTSigningKeyPath: keyPath,
		SessionTTLSecs: 3600, AccessTokenTTLSecs: 3600, RefreshTokenTTLSecs: 3600,
		FunctionsArtifactStore: "file://" + t.TempDir(),
	}
	r := chi.NewRouter()
	_, err = WirePlatform(r, pool, cfg, dispatch.Settings{})
	require.NoError(t, err)
	repos := buildRepos(pool)
	svcs, err := buildServices(cfg, pool, repos)
	require.NoError(t, err)

	newApp = func(code string) string {
		saID := string(ids.NewPrincipalID())
		appID := tsid.Generate(tsid.Application)
		_, err := pool.Exec(ctx, `INSERT INTO iam_principals (id, type, name, active, all_applications) VALUES ($1, 'SERVICE', $2, TRUE, FALSE)`, saID, code+" SA")
		require.NoError(t, err)
		_, err = pool.Exec(ctx, `INSERT INTO app_applications (id, code, name, service_account_id) VALUES ($1, $2, $2, $3)`, appID, code, saID)
		require.NoError(t, err)
		_, err = pool.Exec(ctx, `INSERT INTO iam_principal_application_access (principal_id, application_id) VALUES ($1, $2)`, saID, appID)
		require.NoError(t, err)
		p, err := repos.principalRepo.FindByID(ctx, ids.PrincipalID(saID))
		require.NoError(t, err)
		require.NotNil(t, p)
		tok, err := svcs.authSvc.GenerateAccessTokenWithScope(p, []string{"platform:application-service:event-type:create"})
		require.NoError(t, err)
		return tok
	}
	srv = httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return srv, pool, newApp
}

type skSyncResult struct {
	ApplicationCode string   `json:"applicationCode"`
	Created         uint32   `json:"created"`
	Updated         uint32   `json:"updated"`
	Deleted         uint32   `json:"deleted"`
	Unchanged       uint32   `json:"unchanged"`
	SyncedCodes     []string `json:"syncedCodes"`
	Code            string   `json:"error"`
}

func skSync(t *testing.T, srv *httptest.Server, token, app string, remove bool, keys ...string) (int, skSyncResult) {
	t.Helper()
	if keys == nil {
		keys = []string{}
	}
	body, err := json.Marshal(map[string]any{"keys": keys})
	require.NoError(t, err)
	u := srv.URL + "/api/applications/" + app + "/searchable-keys/sync"
	if remove {
		u += "?removeUnlisted=true"
	}
	req, err := http.NewRequest(http.MethodPost, u, bytes.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	var out skSyncResult
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// skRows is the application's keys with their sources.
func skRows(t *testing.T, pool *pgxpool.Pool, app string) map[string]string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT key, source FROM msg_searchable_keys WHERE application_code = $1`, app)
	require.NoError(t, err)
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, s string
		require.NoError(t, rows.Scan(&k, &s))
		out[k] = s
	}
	require.NoError(t, rows.Err())
	return out
}

func skConsoleDeclare(t *testing.T, pool *pgxpool.Pool, app, key string) {
	t.Helper()
	_, err := usecaseop.Run(testpg.AnchorCtx(), testpg.NewUoW(t), skops.DeclareSearchableKey(searchkey.NewRepository(pool)),
		skops.DeclareCommand{ApplicationCode: app, Key: key}, testpg.TestEC())
	require.NoError(t, err)
}

// skListen is a connection LISTENing on the keys channel.
func skListen(t *testing.T, pool *pgxpool.Pool) *pgx.Conn {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.ConnectConfig(ctx, pool.Config().ConnConfig.Copy())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	_, err = conn.Exec(ctx, "LISTEN "+searchkey.NotifyChannel)
	require.NoError(t, err)
	return conn
}

// skNotifications counts the notifications arriving within d.
func skNotifications(conn *pgx.Conn, d time.Duration) int {
	n := 0
	deadline := time.Now().Add(d)
	for {
		ctx, cancel := context.WithDeadline(context.Background(), deadline)
		_, err := conn.WaitForNotification(ctx)
		cancel()
		if err != nil {
			return n
		}
		n++
	}
}

// Headline: an application's own service account syncs its keys over HTTP
// through the real routes. The rows are created with source API; the same sync
// again creates nothing and notifies nobody.
func TestSearchableKeysSync_ApplicationCreatesThenIsIdempotent(t *testing.T) {
	srv, pool, newApp := skSyncPlatform(t)
	const app = "skhead"
	tok := newApp(app)
	conn := skListen(t, pool)

	status, res := skSync(t, srv, tok, app, false, "order", "shipment")
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, app, res.ApplicationCode)
	assert.Equal(t, uint32(2), res.Created)
	assert.Equal(t, uint32(0), res.Unchanged)
	assert.Equal(t, []string{"order", "shipment"}, res.SyncedCodes)
	assert.Equal(t, map[string]string{"order": "API", "shipment": "API"}, skRows(t, pool, app))
	assert.Equal(t, 1, skNotifications(conn, 2*time.Second), "two keys created: one notification")

	status, res = skSync(t, srv, tok, app, false, "order", "shipment", "order")
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, uint32(0), res.Created)
	assert.Equal(t, uint32(2), res.Unchanged)
	assert.Equal(t, 0, skNotifications(conn, time.Second), "an unchanged sync sends no notification")
	assert.Equal(t, map[string]string{"order": "API", "shipment": "API"}, skRows(t, pool, app))
}

// removeUnlisted removes API keys absent from the payload and keeps a key the
// console declared; without it nothing is removed.
func TestSearchableKeysSync_RemoveUnlistedKeepsConsoleKeys(t *testing.T) {
	srv, pool, newApp := skSyncPlatform(t)
	const app = "skremove"
	tok := newApp(app)
	skConsoleDeclare(t, pool, app, "invoice")
	status, _ := skSync(t, srv, tok, app, false, "order", "shipment")
	require.Equal(t, http.StatusOK, status)

	status, res := skSync(t, srv, tok, app, false, "order")
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, uint32(0), res.Deleted)
	assert.Equal(t, map[string]string{"order": "API", "shipment": "API", "invoice": "UI"}, skRows(t, pool, app), "without removeUnlisted nothing is removed")

	conn := skListen(t, pool)
	status, res = skSync(t, srv, tok, app, true, "order")
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, uint32(1), res.Deleted)
	assert.Equal(t, uint32(1), res.Unchanged)
	assert.Equal(t, map[string]string{"order": "API", "invoice": "UI"}, skRows(t, pool, app))
	assert.Equal(t, 1, skNotifications(conn, 2*time.Second))
}

// A key the console declared and the code lists stays UI.
func TestSearchableKeysSync_ConsoleKeyListedStaysUI(t *testing.T) {
	srv, pool, newApp := skSyncPlatform(t)
	const app = "skui"
	tok := newApp(app)
	skConsoleDeclare(t, pool, app, "invoice")
	status, res := skSync(t, srv, tok, app, true, "invoice")
	require.Equal(t, http.StatusOK, status)
	assert.Equal(t, uint32(0), res.Created)
	assert.Equal(t, uint32(1), res.Unchanged)
	assert.Equal(t, map[string]string{"invoice": "UI"}, skRows(t, pool, app))
}

// Another application's service account is refused and nothing changes.
func TestSearchableKeysSync_OtherApplicationRefused(t *testing.T) {
	srv, pool, newApp := skSyncPlatform(t)
	tokA := newApp("skaa")
	newApp("skbb")
	status, res := skSync(t, srv, tokA, "skbb", true, "order")
	assert.Equal(t, http.StatusForbidden, status, "%+v", res)
	assert.Empty(t, skRows(t, pool, "skbb"))
	assert.Empty(t, skRows(t, pool, "skaa"))
}

// The 21st key (both sources counted) refuses the whole sync.
func TestSearchableKeysSync_TwentyFirstKeyRefusesTheWholeSync(t *testing.T) {
	srv, pool, newApp := skSyncPlatform(t)
	const app = "sklimit"
	tok := newApp(app)
	skConsoleDeclare(t, pool, app, "console-key")
	keys := make([]string, 0, 20)
	for i := range 20 {
		keys = append(keys, fmt.Sprintf("k%02d", i))
	}
	// 1 console key + 20 listed = 21
	status, res := skSync(t, srv, tok, app, false, keys...)
	assert.Equal(t, http.StatusConflict, status)
	assert.Equal(t, "TOO_MANY_KEYS", res.Code)
	assert.Equal(t, map[string]string{"console-key": "UI"}, skRows(t, pool, app), "nothing written")

	// 1 + 19 = 20 is allowed, and a later sync that swaps keys stays within the limit.
	status, _ = skSync(t, srv, tok, app, false, keys[:19]...)
	require.Equal(t, http.StatusOK, status)
	assert.Len(t, skRows(t, pool, app), 20)
	status, _ = skSync(t, srv, tok, app, true, append([]string{"fresh"}, keys[:18]...)...)
	require.Equal(t, http.StatusOK, status, "removing one while adding one ends at 20")
	assert.Len(t, skRows(t, pool, app), 20)
	status, res = skSync(t, srv, tok, app, true, append([]string{"fresh", "fresh2", "fresh3"}, keys[:18]...)...)
	assert.Equal(t, http.StatusConflict, status)
	assert.Equal(t, "TOO_MANY_KEYS", res.Code)
}

// An invalid key anywhere in the payload is a 400 and nothing is written.
func TestSearchableKeysSync_InvalidKeyWritesNothing(t *testing.T) {
	srv, pool, newApp := skSyncPlatform(t)
	const app = "skbad"
	tok := newApp(app)
	for _, bad := range []string{"", " lead", "trail ", strings.Repeat("x", 101)} {
		status, res := skSync(t, srv, tok, app, false, "good", bad)
		assert.Equal(t, http.StatusBadRequest, status, "key %q: %+v", bad, res)
	}
	assert.Empty(t, skRows(t, pool, app))
}

// A searchkey.Cache with its own listener sees a synced key within two seconds.
func TestSearchableKeysSync_CacheSeesSyncedKey(t *testing.T) {
	srv, pool, newApp := skSyncPlatform(t)
	const app = "skcache"
	tok := newApp(app)
	ctx, cancel := context.WithCancel(context.Background())
	cache := searchkey.NewCache(pool, nil)
	cache.ReloadInterval = time.Hour
	done := make(chan struct{})
	go func() { defer close(done); cache.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	select {
	case <-cache.Listening():
	case <-time.After(10 * time.Second):
		t.Fatal("the cache never started listening")
	}
	require.Empty(t, cache.Keys(app))

	status, _ := skSync(t, srv, tok, app, false, "order")
	require.Equal(t, http.StatusOK, status)
	require.Eventually(t, func() bool {
		_, ok := cache.Keys(app)["order"]
		return ok
	}, 2*time.Second, 50*time.Millisecond)

	status, _ = skSync(t, srv, tok, app, true)
	require.Equal(t, http.StatusOK, status)
	require.Eventually(t, func() bool { return len(cache.Keys(app)) == 0 }, 2*time.Second, 50*time.Millisecond)
}
