package pages

import (
	"context"
	"encoding/hex"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/searchkey"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// fakeKeyStore is the declared keys and the operations over them.
type fakeKeyStore struct {
	keys     []searchkey.SearchableKey
	declares []string
	removes  []string
	err      error
}

func (f *fakeKeyStore) ListAll(context.Context) ([]searchkey.SearchableKey, error) {
	return slices.Clone(f.keys), nil
}

func (f *fakeKeyStore) Declare(_ context.Context, app, key string) error {
	f.declares = append(f.declares, app+"/"+key)
	if f.err != nil {
		return f.err
	}
	f.keys = append(f.keys, searchkey.SearchableKey{ApplicationCode: app, Key: key})
	return nil
}

func (f *fakeKeyStore) Remove(_ context.Context, app, key string) error {
	f.removes = append(f.removes, app+"/"+key)
	f.keys = slices.DeleteFunc(f.keys, func(k searchkey.SearchableKey) bool { return k.ApplicationCode == app && k.Key == key })
	return f.err
}

func appKeysRec(t *testing.T, h *appHarness, ks *fakeKeyStore, ac *auth.AuthContext, q req) string {
	t.Helper()
	page := &Applications{Apps: h.store, Ops: h.ops, Logins: fakeLogins{"app_1": true}, Docs: fakeDocs{}, Keys: ks, KeyOps: ks, Shell: shellForTest()}
	return serveMounted(t, ac, q, page).Body.String()
}

func TestApplicationKeys_SectionAndAdvice(t *testing.T) {
	h, ks := newAppHarness(), &fakeKeyStore{keys: []searchkey.SearchableKey{{ApplicationCode: "orders", Key: "order"}, {ApplicationCode: "billing", Key: "invoice"}}}
	body := appKeysRec(t, h, ks, anchorAdmin(), req{target: "/ui/applications/app_1", datastar: true})
	mustContain(t, body, "Searchable keys", `id="app-keys"`, "<code>order</code>", "Add key", `action="/ui/applications/app_1/search-keys"`,
		`data-action="/ui/applications/app_1/search-keys/`+hex.EncodeToString([]byte("order"))+`/remove"`,
		"Events and dispatch jobs can be found by these keys. Only declare keys whose values identify one record or a handful, such as an order number or a shipment id. Do not declare short codes that repeat (a daily counter, a status): look up the full id first. A key is searchable from the moment it is declared; earlier records are not indexed.")
	mustNotContain(t, body, "invoice", "No keys are declared")
	mustContain(t, appKeysRec(t, h, ks, anchorAdmin(), req{target: "/ui/applications/app_1"}), `<dialog id="app-key-remove"`)
	empty := appKeysRec(t, newAppHarness(), &fakeKeyStore{}, anchorAdmin(), req{target: "/ui/applications/app_1", datastar: true})
	mustContain(t, empty, "No keys are declared")
	// Not wired: no section.
	plain := h.do(t, anchorAdmin(), req{target: "/ui/applications/app_1", datastar: true})
	mustNotContain(t, plain, "Searchable keys")
}

func TestApplicationKeys_AddAndRemove(t *testing.T) {
	h, ks := newAppHarness(), &fakeKeyStore{}
	added := appKeysRec(t, h, ks, anchorAdmin(), req{method: http.MethodPost, target: "/ui/applications/app_1/search-keys", datastar: true, form: url.Values{"key": {"  order  "}}})
	assert.Equal(t, []string{"orders/order"}, ks.declares, "the application's code and the trimmed key")
	mustContain(t, added, `id="app-keys"`, "<code>order</code>")
	removed := appKeysRec(t, h, ks, anchorAdmin(), req{method: http.MethodPost, target: "/ui/applications/app_1/search-keys/" + hex.EncodeToString([]byte("order")) + "/remove", datastar: true, form: url.Values{}})
	assert.Equal(t, []string{"orders/order"}, ks.removes)
	mustContain(t, removed, "No keys are declared")
	// A hand-made key id that is not hex is not found, nothing runs.
	appKeysRec(t, h, ks, anchorAdmin(), req{method: http.MethodPost, target: "/ui/applications/app_1/search-keys/zz/remove", datastar: true, form: url.Values{}})
	assert.Len(t, ks.removes, 1)
}

func TestApplicationKeys_RefusalsShowInTheSection(t *testing.T) {
	h := newAppHarness()
	for name, c := range map[string]struct {
		err  error
		want string
	}{
		"already declared": {usecase.Conflict("KEY_EXISTS", "Key 'order' is already searchable for 'orders'"), "already searchable"},
		"too many":         {usecase.BusinessRule("TOO_MANY_KEYS", "an application may declare at most 20 searchable keys"), "at most 20"},
		"invalid":          {usecase.Validation("INVALID_KEY", "key must be 1 to 100 characters with no leading or trailing space"), "key must be"},
	} {
		t.Run(name, func(t *testing.T) {
			ks := &fakeKeyStore{err: c.err}
			body := appKeysRec(t, h, ks, anchorAdmin(), req{method: http.MethodPost, target: "/ui/applications/app_1/search-keys", datastar: true, form: url.Values{"key": {"order"}}})
			mustContain(t, body, `id="app-keys"`, c.want, `value="order"`, `aria-invalid="true"`)
		})
	}
}

func TestApplicationKeys_PermissionsGateTheControlsAndThePosts(t *testing.T) {
	h, ks := newAppHarness(), &fakeKeyStore{keys: []searchkey.SearchableKey{{ApplicationCode: "orders", Key: "order"}}}
	viewer := connUser(appViewPerm)
	body := appKeysRec(t, h, ks, viewer, req{target: "/ui/applications/app_1", datastar: true})
	mustContain(t, body, "Searchable keys", "<code>order</code>")
	mustNotContain(t, body, "Add key", "/search-keys")
	mustNotContain(t, appKeysRec(t, h, ks, viewer, req{target: "/ui/applications/app_1"}), `app-key-remove`)

	post := func(ac *auth.AuthContext, target string) int {
		page := &Applications{Apps: h.store, Ops: h.ops, Keys: ks, KeyOps: ks, Shell: shellForTest()}
		return serveMounted(t, ac, req{method: http.MethodPost, target: target, form: url.Values{"key": {"x"}}}, page).Code
	}
	assert.Equal(t, http.StatusForbidden, post(viewer, "/ui/applications/app_1/search-keys"))
	assert.Equal(t, http.StatusForbidden, post(viewer, "/ui/applications/app_1/search-keys/"+hex.EncodeToString([]byte("order"))+"/remove"))
	// A client-scoped user holding the permissions is refused too: anchor only.
	clientAdmin := &auth.AuthContext{
		PrincipalID: "p", Scope: auth.ScopeClient, Clients: []string{"clt_1"}, Roles: []string{"r"}, AllApplications: true, PrincipalType: auth.PrincipalTypeUser,
		Permissions: []string{appViewPerm, "platform:messaging:event-type:create", "platform:messaging:event-type:delete"},
	}
	assert.Equal(t, http.StatusForbidden, post(clientAdmin, "/ui/applications/app_1/search-keys"))
	mustNotContain(t, appKeysRec(t, h, ks, clientAdmin, req{target: "/ui/applications/app_1", datastar: true}), "Add key")
	assert.Empty(t, ks.declares)
	assert.Empty(t, ks.removes)

	// Create without delete: the Add control, no Remove.
	adder := connUser(appViewPerm, "platform:messaging:event-type:create")
	body = appKeysRec(t, h, ks, adder, req{target: "/ui/applications/app_1", datastar: true})
	mustContain(t, body, "Add key")
	mustNotContain(t, body, `data-action="/ui/applications/app_1/search-keys/`)
	assert.Equal(t, http.StatusForbidden, post(adder, "/ui/applications/app_1/search-keys/"+hex.EncodeToString([]byte("order"))+"/remove"))
	require.Empty(t, ks.removes)
}

// A key an application's sync created (source API) carries a "from code" tag; a key declared in
// the console does not.
func TestApplicationKeys_FromCodeTagOnAPIKeysOnly(t *testing.T) {
	h := newAppHarness()
	ks := &fakeKeyStore{keys: []searchkey.SearchableKey{
		{ApplicationCode: "orders", Key: "order", Source: searchkey.SourceAPI},
		{ApplicationCode: "orders", Key: "invoice", Source: searchkey.SourceUI},
	}}
	body := appKeysRec(t, h, ks, anchorAdmin(), req{target: "/ui/applications/app_1", datastar: true})
	mustContain(t, body, "<code>order</code>", "<code>invoice</code>", "from code")
	assert.Equal(t, 1, strings.Count(body, "from code"), "only the API key is tagged")
	assert.Equal(t, 1, strings.Count(body, `data-testid="app-key-from-code"`))
	i, j := strings.Index(body, "<code>invoice</code>"), strings.Index(body, "from code")
	require.True(t, i >= 0 && j >= 0 && i < j, "invoice precedes order and the tag follows order")
}
