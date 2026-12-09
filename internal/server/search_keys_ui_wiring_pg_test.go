//go:build integration

package server

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/go-sdk/tsid"
)

// The console server wires the Find by key tabs and the Searchable keys
// section: a signed-in anchor user, through the whole router (WirePlatform),
// is offered the tabs on the events and dispatch jobs pages, the key form
// lists a key declared on an application, and the application's page shows its
// section and the Add control. A page the wiring left out would show none of it.
func TestUIWiresTheKeySearchPages(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	x := newSAHarness(t, 0)
	pid, _ := x.newUser()
	var roleID string
	require.NoError(t, pool.QueryRow(ctx, `SELECT r.id FROM iam_roles r JOIN iam_principal_roles pr ON pr.role_name = r.name WHERE pr.principal_id = $1`, pid).Scan(&roleID))
	for _, perm := range []string{
		"platform:messaging:event:view", "platform:messaging:dispatch-job:view", "platform:admin:application:view",
		"platform:messaging:event-type:create", "platform:messaging:event-type:delete",
	} {
		_, err := pool.Exec(ctx, `INSERT INTO iam_role_permissions (role_id, permission) VALUES ($1, $2) ON CONFLICT DO NOTHING`, roleID, perm)
		require.NoError(t, err)
	}
	cookie := x.mintNow(pid)

	code := "wirekeys" + strings.ToLower(tsid.GenerateUntyped())[5:]
	appID := tsid.Generate(tsid.Application)
	_, err := pool.Exec(ctx, `INSERT INTO app_applications (id, code, name) VALUES ($1, $2, $2)`, appID, code)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO msg_searchable_keys (application_code, key, created_at) VALUES ($1, 'wireorder', now())`, code)
	require.NoError(t, err)

	get := func(path string) string {
		t.Helper()
		w := x.send(http.MethodGet, path, "", cookie, "")
		require.Equal(t, http.StatusOK, w.Code, "%s: %s", path, w.Body.String())
		return w.Body.String()
	}
	for _, path := range []string{"/ui/events?view=key", "/ui/dispatch-jobs?view=key"} {
		body := get(path)
		assert.Contains(t, body, `data-testid="key-tabs"`, "%s: the Find by key tab", path)
		assert.Contains(t, body, ">wireorder ("+code+")<", "%s: the declared key is offered", path)
	}
	assert.Contains(t, get("/ui/events"), `data-testid="key-tabs"`, "the Browse view carries the tabs too")
	app := get("/ui/applications/" + appID)
	assert.Contains(t, app, "Searchable keys")
	assert.Contains(t, app, "<code>wireorder</code>")
	assert.Contains(t, app, "Add key")
}
