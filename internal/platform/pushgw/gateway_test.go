package pushgw

import (
	"bytes"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInstanceEnvBoundsTheModulesPool(t *testing.T) {
	poolMax := func(raw string, max int) string {
		t.Helper()
		env, err := instanceEnv(raw, max)
		require.NoError(t, err)
		return env["DATABASE_INSTANCES_MAIN_POOL_MAX"]
	}
	assert.Equal(t, "10", poolMax("postgres://u:p@h:5432/db?sslmode=disable", 0))
	assert.Equal(t, "4", poolMax("postgres://u:p@h/db", 4))
	assert.Equal(t, "25", poolMax("postgres://u:p@h/db?pool_max_conns=25", 4), "the URL's own setting wins")

	_, err := instanceEnv("postgres://u:p@h/db?pool_max_conns=many", 4)
	assert.Error(t, err)
}

// The URL handed to the framework never holds the password: it goes to the instance's password,
// which the framework declares as a secret and which wins over the URL.
func TestInstanceEnvTakesThePasswordOutOfTheURL(t *testing.T) {
	env, err := instanceEnv("postgres://fc:s%40cret%2Fpw@db.example:5432/flowcatalyst?sslmode=require", 0)
	require.NoError(t, err)
	assert.Equal(t, "postgres://fc@db.example:5432/flowcatalyst?sslmode=require", env["DATABASE_INSTANCES_MAIN_URL"], "the user name stays")
	assert.Equal(t, "s@cret/pw", env["DATABASE_INSTANCES_MAIN_PASSWORD"], "decoded")

	env, err = instanceEnv("postgresql://fc@db.example/flowcatalyst?password=qpw&sslmode=disable", 0)
	require.NoError(t, err)
	assert.Equal(t, "postgresql://fc@db.example/flowcatalyst?sslmode=disable", env["DATABASE_INSTANCES_MAIN_URL"])
	assert.Equal(t, "qpw", env["DATABASE_INSTANCES_MAIN_PASSWORD"], "pgx's password parameter")

	env, err = instanceEnv("postgres://fc:upw@db.example/flowcatalyst?password=qpw", 0)
	require.NoError(t, err)
	assert.NotContains(t, env["DATABASE_INSTANCES_MAIN_URL"], "pw")
	assert.Equal(t, "qpw", env["DATABASE_INSTANCES_MAIN_PASSWORD"], "the parameter wins, as in pgx")

	env, err = instanceEnv("jdbc:postgresql://fc:jpw@db.example/flowcatalyst", 0)
	require.NoError(t, err)
	assert.Equal(t, "postgresql://fc@db.example/flowcatalyst", env["DATABASE_INSTANCES_MAIN_URL"])
	assert.Equal(t, "jpw", env["DATABASE_INSTANCES_MAIN_PASSWORD"])

	env, err = instanceEnv("postgres://fc@db.example/flowcatalyst", 0)
	require.NoError(t, err)
	assert.Equal(t, "postgres://fc@db.example/flowcatalyst", env["DATABASE_INSTANCES_MAIN_URL"])
	assert.NotContains(t, env, "DATABASE_INSTANCES_MAIN_PASSWORD", "no password, no secret")
}

// A URL that does not parse is refused without repeating it: it may hold the password.
func TestInstanceEnvErrorNeverEchoesTheURL(t *testing.T) {
	for _, raw := range []string{"://fc:hunter2@bad", "postgres://fc:hunter2@h:port/db", "postgres://fc:hunter2@h/db%zz"} {
		_, err := instanceEnv(raw, 0)
		require.Error(t, err, raw)
		assert.NotContains(t, err.Error(), "hunter2")
		assert.NotContains(t, err.Error(), "fc:")
	}
}

// The configuration file names the database instance main and holds no value of it but a
// placeholder URL, which the environment replaces.
func TestInstanceConfigDirNamesTheInstance(t *testing.T) {
	dir, err := instanceConfigDir()
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	raw, err := os.ReadFile(filepath.Join(dir, "application.yaml"))
	require.NoError(t, err)
	assert.Equal(t, instanceConfig, string(raw))
}

// fieldScope touches only a field worker's subscribe, removes only the tickets of other
// applications, and leaves every other body as it was.
func TestFieldScopeNarrowsOnlyAFieldWorkersTickets(t *testing.T) {
	jwt := func(claims string) string {
		enc := func(s string) string {
			return strings.TrimRight(strings.NewReplacer("+", "-", "/", "_").Replace(b64(s)), "=")
		}
		return enc(`{"alg":"EdDSA"}`) + "." + enc(claims) + ".c2ln"
	}
	token := jwt(`{"aud":"alpha"}`)
	own, foreign := jwt(`{"iss":"alpha"}`), jwt(`{"iss":"beta"}`)

	seen := func(method, path, auth, body string) string {
		var got string
		h := fieldScope(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			got = string(b)
			if r.ContentLength >= 0 {
				assert.Equal(t, int64(len(b)), r.ContentLength, "the length follows the body")
			}
		}))
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		h.ServeHTTP(httptest.NewRecorder(), req)
		return got
	}
	body := `{"topics":["alpha:a:1"],"tickets":["` + own + `","` + foreign + `","not-a-jwt"],"client":"c1"}`

	got := seen(http.MethodPost, "/api/push/subscriptions", "DPoP "+token, body)
	assert.NotContains(t, got, foreign)
	assert.Contains(t, got, own)
	assert.Contains(t, got, "not-a-jwt", "an unreadable ticket stays: the module answers it")
	assert.Contains(t, got, `"client":"c1"`)
	assert.Contains(t, got, `"topics":["alpha:a:1"]`)

	assert.Equal(t, body, seen(http.MethodPost, "/api/push/subscriptions", "Bearer "+token, body), "not a field worker")
	assert.Equal(t, body, seen(http.MethodPost, "/api/push/subscriptions", "", body), "no credential")
	assert.Equal(t, body, seen(http.MethodPost, "/api/push/other", "DPoP "+token, body), "another route")
	assert.Equal(t, body, seen(http.MethodGet, "/api/push/subscriptions", "DPoP "+token, body), "another method")
	assert.Equal(t, body, seen(http.MethodPost, "/api/push/subscriptions", "DPoP garbage", body), "a token with no readable application")
	assert.Equal(t, "not json", seen(http.MethodPost, "/api/push/subscriptions", "DPoP "+token, "not json"))
	noTickets := `{"topics":["alpha:a:1"]}`
	assert.Equal(t, noTickets, seen(http.MethodPost, "/api/push/subscriptions", "DPoP "+token, noTickets))
	allOwn := `{"topics":["alpha:a:1"],"tickets":["` + own + `"]}`
	assert.Equal(t, allOwn, seen(http.MethodPost, "/api/push/subscriptions", "DPoP "+token, allOwn), "nothing to remove: byte for byte")
}

func TestAppAccessPermission(t *testing.T) {
	assert.Equal(t, "fc:push:app:alpha", AppAccessPermission("alpha"))
	assert.Equal(t, 4, len(strings.Split(AppAccessPermission("alpha"), ":")), "four segments, so a wildcard holder matches")
}

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
