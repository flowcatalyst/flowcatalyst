package pages

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/event"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/searchkey"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
)

type fakeKeyDir struct {
	keys []searchkey.SearchableKey
	err  error
}

func (f fakeKeyDir) ListAll(context.Context) ([]searchkey.SearchableKey, error) { return f.keys, f.err }

// declared is what the tests' applications declared: "order" twice (two
// applications), "sku" once.
func declared() fakeKeyDir {
	return fakeKeyDir{keys: []searchkey.SearchableKey{
		{ApplicationCode: "acme", Key: "order"}, {ApplicationCode: "acme", Key: "sku"}, {ApplicationCode: "billing", Key: "order"},
	}}
}

type evKeyCall struct {
	q     event.KeyQuery
	scope *[]string
	f     event.FilterParams
}

type fakeEventKeys struct {
	calls []evKeyCall
	res   event.KeyResult
}

func (f *fakeEventKeys) FindByKey(_ context.Context, q event.KeyQuery, scope *[]string, filters event.FilterParams) (event.KeyResult, error) {
	f.calls = append(f.calls, evKeyCall{q, scope, filters})
	return f.res, nil
}

type djKeyCall struct {
	q     dispatchjob.KeyQuery
	scope *[]string
	f     dispatchjob.FilterParams
}

type fakeDJKeys struct {
	calls []djKeyCall
	res   dispatchjob.KeyResult
}

func (f *fakeDJKeys) FindByKey(_ context.Context, q dispatchjob.KeyQuery, scope *[]string, filters dispatchjob.FilterParams) (dispatchjob.KeyResult, error) {
	f.calls = append(f.calls, djKeyCall{q, scope, filters})
	return f.res, nil
}

func clientUser(perm string, clients ...string) *auth.AuthContext {
	return &auth.AuthContext{PrincipalID: "p", Scope: auth.ScopeClient, Clients: clients, Roles: []string{"r"}, Permissions: []string{perm}, PrincipalType: auth.PrincipalTypeUser, AllApplications: true}
}

func evKeyPage(store *fakeEventStore, keys *fakeEventKeys, dir KeyDirectory) *Events {
	return &Events{Events: store, Clients: newCliHarness().store, Shell: shellForTest(), Keys: keys, KeyDefs: dir}
}

func newEvKeys() *fakeEventKeys {
	e1, e2 := ev("0EVENTID0000001", "orders:sales:order:created", "clt_1", 1), ev("0EVENTID0000002", "orders:sales:order:updated", "clt_1", 2)
	return &fakeEventKeys{res: event.KeyResult{Events: []event.Event{e1, e2}}}
}

const evKeyURL = "/ui/events?view=key&client=clt_1&key=order&value=A-1001"

func TestEventsKeyTab_RendersAndReadsNothingUntilChosen(t *testing.T) {
	for name, target := range map[string]string{
		"no client":      "/ui/events?view=key&key=order&value=A-1001",
		"no key":         "/ui/events?view=key&client=clt_1&value=A-1001",
		"no value":       "/ui/events?view=key&client=clt_1&key=order",
		"nothing chosen": "/ui/events?view=key",
	} {
		t.Run(name, func(t *testing.T) {
			keys := newEvKeys()
			body := serveMounted(t, anchorAdmin(), req{target: target}, evKeyPage(newEvStore(), keys, declared())).Body.String()
			mustContain(t, body, `data-testid="key-tabs"`, ">Browse<", ">Find by key<", `aria-current="page">Find by key`, keyHintText,
				`id="ev-key-client"`, `id="ev-key-key"`, `id="ev-key-value"`, `id="ev-key-from"`, `id="ev-key-to"`, `data-testid="key-search"`,
				"Acme &lt;Corp&gt;", `>order (acme, billing)<`, `>sku (acme)<`)
			mustNotContain(t, body, "0EVENTID0000001", "window-label")
			assert.Empty(t, keys.calls, "no read before a client, a key and a value are chosen")
		})
	}
}

func TestEventsKeyTab_BrowseKeepsItsWindowAndGainsTheTabs(t *testing.T) {
	keys := newEvKeys()
	body := serveMounted(t, anchorAdmin(), req{target: "/ui/events"}, evKeyPage(newEvStore(), keys, declared())).Body.String()
	mustContain(t, body, `data-testid="key-tabs"`, `aria-current="page">Browse`, `href="/ui/events?view=key"`, `data-testid="window-label"`, "Showing the 3 most recent events")
	mustNotContain(t, body, `id="ev-key-client"`)
	assert.Empty(t, keys.calls)
	// Not wired: no tabs, as before.
	plain := serveMounted(t, anchorAdmin(), req{target: "/ui/events"}, &Events{Events: newEvStore(), Clients: newCliHarness().store, Shell: shellForTest()}).Body.String()
	mustNotContain(t, plain, "key-tabs", "Find by key")
}

func TestEventsKeyTab_RunsTheSearchAndOpensTheDrawer(t *testing.T) {
	keys := newEvKeys()
	page := evKeyPage(newEvStore(), keys, declared())
	body := serveMounted(t, anchorAdmin(), req{target: evKeyURL}, page).Body.String()
	require.Len(t, keys.calls, 1)
	c := keys.calls[0]
	assert.Equal(t, event.KeyQuery{ClientID: "clt_1", Key: "order", Value: "A-1001"}, c.q, "exactly the chosen client, key and value, no dates")
	assert.Nil(t, c.scope, "an anchor is not scoped")
	mustContain(t, body, `href="/ui/events/0EVENTID0000001"`, `href="/ui/events/0EVENTID0000002"`, "orders:sales:order:created", `value="A-1001"`)
	mustNotContain(t, body, keyCapText, keyHintText, "Showing the", "ev-pager")

	// A row's link opens the drawer (the page's own detail route).
	drawer := serveMounted(t, anchorAdmin(), req{target: "/ui/events/0EVENTID0000001", datastar: true}, page).Body.String()
	mustContain(t, drawer, "0EVENTID0000001", "orders:sales:order:created")

	// A client user is scoped to their own clients.
	scoped := clientUser(evViewPermTest, "clt_1")
	serveMounted(t, scoped, req{target: evKeyURL}, page)
	require.Len(t, keys.calls, 2)
	require.NotNil(t, keys.calls[1].scope)
	assert.Equal(t, []string{"clt_1"}, *keys.calls[1].scope)
}

// "(no client)" is a choice of the Client select, for the records that have
// none; choosing it reaches the read as searchkey.NoClient, and a scoped caller
// may choose it too (the read applies their scope to what it finds).
func TestEventsKeyTab_NoClientIsAChoice(t *testing.T) {
	keys := newEvKeys()
	page := evKeyPage(newEvStore(), keys, declared())
	body := serveMounted(t, anchorAdmin(), req{target: "/ui/events?view=key"}, page).Body.String()
	mustContain(t, body, `value="none"`, "(no client)")
	require.Empty(t, keys.calls, "showing the choice reads nothing")

	target := "/ui/events?view=key&client=none&key=order&value=A-1001"
	body = serveMounted(t, anchorAdmin(), req{target: target}, page).Body.String()
	require.Len(t, keys.calls, 1)
	assert.Equal(t, event.KeyQuery{ClientID: searchkey.NoClient, Key: "order", Value: "A-1001"}, keys.calls[0].q)
	mustNotContain(t, body, `>none<`)

	rec := serveMounted(t, clientUser(evViewPermTest, "clt_1"), req{target: target}, page)
	assert.Equal(t, http.StatusOK, rec.Code, "no client is not a client outside the caller's scope")
	require.Len(t, keys.calls, 2)
	require.NotNil(t, keys.calls[1].scope)
	assert.Equal(t, []string{"clt_1"}, *keys.calls[1].scope, "the caller's scope still reaches the read")
}

func TestEventsKeyTab_NarrowingFiltersReachTheRead(t *testing.T) {
	keys := newEvKeys()
	target := evKeyURL + "&applications=orders&types=orders:sales:order:created&q=svc&clients=clt_2"
	serveMounted(t, anchorAdmin(), req{target: target}, evKeyPage(newEvStore(), keys, declared()))
	require.Len(t, keys.calls, 1)
	f := keys.calls[0].f
	assert.Equal(t, []string{"orders"}, f.Applications)
	assert.Equal(t, []string{"orders:sales:order:created"}, f.Types)
	require.NotNil(t, f.Source)
	assert.Equal(t, "svc", *f.Source)
	assert.Empty(t, f.ClientIDs, "the client is the one chosen in the form, not a facet")
	assert.Equal(t, "clt_1", keys.calls[0].q.ClientID)
}

func TestEventsKeyTab_ClientOutsideScopeIsRefusedAndNothingIsRead(t *testing.T) {
	keys := newEvKeys()
	rec := serveMounted(t, clientUser(evViewPermTest, "clt_1"), req{target: "/ui/events?view=key&client=clt_2&key=order&value=A-1001"}, evKeyPage(newEvStore(), keys, declared()))
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Empty(t, keys.calls)
	// Through Datastar too.
	rec = serveMounted(t, clientUser(evViewPermTest, "clt_1"), req{target: "/ui/events?view=key&client=clt_2&key=order&value=A-1001", datastar: true}, evKeyPage(newEvStore(), keys, declared()))
	mustContain(t, rec.Body.String(), "no access to this client")
	assert.Empty(t, keys.calls)
}

func TestEventsKeyTab_CapMessage(t *testing.T) {
	keys := newEvKeys()
	page := evKeyPage(newEvStore(), keys, declared())
	mustNotContain(t, serveMounted(t, anchorAdmin(), req{target: evKeyURL}, page).Body.String(), keyCapText)
	keys.res.CapReached = true
	mustContain(t, serveMounted(t, anchorAdmin(), req{target: evKeyURL}, page).Body.String(), "Showing the newest 1,000 matches. Narrow the date range or add a filter.")
	live := serveMounted(t, anchorAdmin(), req{target: evKeyURL, datastar: true}, page).Body.String()
	mustContain(t, live, `id="ev-key-notice"`, keyCapText)
}

func TestEventsKeyTab_DatesReachTheRead(t *testing.T) {
	keys := newEvKeys()
	page := evKeyPage(newEvStore(), keys, declared())
	serveMounted(t, anchorAdmin(), req{target: evKeyURL + "&from=2026-12-01T10:30&to=2026-12-02"}, page)
	serveMounted(t, anchorAdmin(), req{target: evKeyURL}, page)
	require.Len(t, keys.calls, 2)
	require.NotNil(t, keys.calls[0].q.Since)
	require.NotNil(t, keys.calls[0].q.Until)
	assert.True(t, keys.calls[0].q.Since.Equal(time.Date(2026, 12, 1, 10, 30, 0, 0, time.UTC)))
	assert.True(t, keys.calls[0].q.Until.Equal(time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)), "a To day ends at the start of the next")
	assert.Nil(t, keys.calls[1].q.Since, "empty means no bound")
	assert.Nil(t, keys.calls[1].q.Until)
}

func TestEventsKeyTab_NoDeclaredKeys(t *testing.T) {
	keys := newEvKeys()
	body := serveMounted(t, anchorAdmin(), req{target: evKeyURL}, evKeyPage(newEvStore(), keys, fakeKeyDir{})).Body.String()
	mustContain(t, body, `data-testid="key-none"`, "No searchable keys are declared yet", `href="/ui/applications"`)
	mustNotContain(t, body, `data-testid="key-search"`, `id="ev-key-value"`, "0EVENTID0000001")
	assert.Empty(t, keys.calls)
}

func TestEventsKeyTab_ApplicationScopedCallerSeesOnlyItsKeys(t *testing.T) {
	ac := anchorAdmin()
	ac.AllApplications, ac.Applications = false, []string{"app_2"} // billing
	page := evKeyPage(newEvStore(), newEvKeys(), declared())
	page.KeyApps = newAppHarness().store
	body := serveMounted(t, ac, req{target: "/ui/events?view=key"}, page).Body.String()
	mustContain(t, body, `>order (billing)<`)
	mustNotContain(t, body, `value="sku"`, "order (acme")
}

func TestEventsKeyTab_URLRoundTrips(t *testing.T) {
	in := "view=key&client=clt_1&key=order&value=A-1001&from=2026-12-01T10%3A30&to=2026-12-02&applications=orders"
	q := parseEvQuery(mustQuery(t, "/x?"+in))
	assert.Equal(t, keySearch{On: true, Client: "clt_1", Key: "order", Value: "A-1001"}, q.Key)
	assert.Equal(t, mustQuery(t, "/x?"+in), mustQuery(t, q.URL()))
	assert.Equal(t, q.URL(), parseEvQuery(mustQuery(t, q.URL())).URL())
	live := serveMounted(t, anchorAdmin(), req{target: "/ui/events?" + in, datastar: true}, evKeyPage(newEvStore(), newEvKeys(), declared())).Body.String()
	mustContain(t, live, "history.replaceState", "view=key", "client=clt_1", "value=A-1001")
}

// ── dispatch jobs ──────────────────────────────────────────────────────

func newDJKeys() *fakeDJKeys {
	return &fakeDJKeys{res: dispatchjob.KeyResult{Jobs: []dispatchjob.DispatchJob{
		djJob("djb_1", "orders:billing:invoice:created", common.DispatchFailed, "clt_1", 1),
		djJob("djb_2", "orders:shipping:parcel:sent", common.DispatchCompleted, "clt_1", 2),
	}}}
}

func djKeyRec(t *testing.T, h *djHarness, keys *fakeDJKeys, dir KeyDirectory, ac *auth.AuthContext, q req) *httptest.ResponseRecorder {
	t.Helper()
	page := &DispatchJobs{Jobs: h.store, Ops: h.ops, Clients: newCliHarness().store, Shell: shellForTest(), Keys: keys, KeyDefs: dir}
	return serveMounted(t, ac, q, h.wire(page))
}

const djKeyURL = "/ui/dispatch-jobs?view=key&client=clt_1&key=order&value=A-1001"

func TestDispatchJobsKeyTab_RendersAndReadsNothingUntilChosen(t *testing.T) {
	for name, target := range map[string]string{
		"no client":      "/ui/dispatch-jobs?view=key&key=order&value=A-1001",
		"no key":         "/ui/dispatch-jobs?view=key&client=clt_1&value=A-1001",
		"no value":       "/ui/dispatch-jobs?view=key&client=clt_1&key=order",
		"nothing chosen": "/ui/dispatch-jobs?view=key",
	} {
		t.Run(name, func(t *testing.T) {
			h, keys := newDJHarness(), newDJKeys()
			body := djKeyRec(t, h, keys, declared(), anchorAdmin(), req{target: target}).Body.String()
			mustContain(t, body, `data-testid="key-tabs"`, `aria-current="page">Find by key`, keyHintText, `id="dj-key-client"`, `id="dj-key-key"`, `id="dj-key-value"`,
				`data-testid="key-search"`, "Acme &lt;Corp&gt;", `>order (acme, billing)<`)
			mustNotContain(t, body, "djb_1", "window-label", "Requeue all matching")
			assert.Empty(t, keys.calls)
			assert.Empty(t, h.store.params, "no list read either")
		})
	}
}

func TestDispatchJobsKeyTab_BrowseUnchangedExceptTheTabs(t *testing.T) {
	h, keys := newDJHarness(), newDJKeys()
	body := djKeyRec(t, h, keys, declared(), anchorAdmin(), req{target: "/ui/dispatch-jobs"}).Body.String()
	mustContain(t, body, `data-testid="key-tabs"`, `aria-current="page">Browse`, `data-testid="window-label"`, "djb_1", "Requeue all matching")
	assert.Empty(t, keys.calls)
}

func TestDispatchJobsKeyTab_RunsTheSearchAndOpensTheDrawer(t *testing.T) {
	h, keys := newDJHarness(), newDJKeys()
	body := djKeyRec(t, h, keys, declared(), anchorAdmin(), req{target: djKeyURL}).Body.String()
	require.Len(t, keys.calls, 1)
	assert.Equal(t, dispatchjob.KeyQuery{ClientID: "clt_1", Key: "order", Value: "A-1001"}, keys.calls[0].q)
	assert.Nil(t, keys.calls[0].scope)
	mustContain(t, body, `href="/ui/dispatch-jobs/djb_1"`, `href="/ui/dispatch-jobs/djb_2"`, "orders:billing:invoice:created")
	mustNotContain(t, body, keyCapText, keyHintText, "dj-pager", "Requeue all matching", "Requeue everything in error")
	drawer := djKeyRec(t, h, keys, declared(), anchorAdmin(), req{target: "/ui/dispatch-jobs/djb_1", datastar: true}).Body.String()
	mustContain(t, drawer, "djb_1", "orders:billing:invoice:created")

	djKeyRec(t, h, keys, declared(), clientUser(djViewPerm, "clt_1"), req{target: djKeyURL})
	require.Len(t, keys.calls, 2)
	require.NotNil(t, keys.calls[1].scope)
	assert.Equal(t, []string{"clt_1"}, *keys.calls[1].scope)
}

func TestDispatchJobsKeyTab_NarrowingFiltersReachTheRead(t *testing.T) {
	h, keys := newDJHarness(), newDJKeys()
	target := djKeyURL + "&statuses=FAILED&applications=orders&codes=orders:billing:invoice:created&subscription=orders*&connection=billing&group=g1&clients=clt_2"
	djKeyRec(t, h, keys, declared(), anchorAdmin(), req{target: target})
	require.Len(t, keys.calls, 1)
	f := keys.calls[0].f
	assert.Equal(t, []string{"FAILED"}, f.Statuses)
	assert.Equal(t, []string{"orders"}, f.Applications)
	assert.Equal(t, []string{"orders:billing:invoice:created"}, f.Codes)
	require.NotNil(t, f.SubscriptionName)
	assert.Equal(t, "orders*", *f.SubscriptionName)
	require.NotNil(t, f.ConnectionCode)
	assert.Equal(t, "billing", *f.ConnectionCode)
	require.NotNil(t, f.MessageGroup)
	assert.Equal(t, "g1", *f.MessageGroup)
	assert.Empty(t, f.ClientIDs)
	assert.Nil(t, f.Since)
	require.Len(t, h.store.resolved, 1, "the by-name references are resolved before the read")
}

func TestDispatchJobsKeyTab_ClientOutsideScopeIsRefusedAndNothingIsRead(t *testing.T) {
	h, keys := newDJHarness(), newDJKeys()
	rec := djKeyRec(t, h, keys, declared(), clientUser(djViewPerm, "clt_1"), req{target: "/ui/dispatch-jobs?view=key&client=clt_2&key=order&value=A-1001"})
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Empty(t, keys.calls)
	assert.Empty(t, h.store.resolved)
}

func TestDispatchJobsKeyTab_CapMessage(t *testing.T) {
	h, keys := newDJHarness(), newDJKeys()
	mustNotContain(t, djKeyRec(t, h, keys, declared(), anchorAdmin(), req{target: djKeyURL}).Body.String(), keyCapText)
	keys.res.CapReached = true
	mustContain(t, djKeyRec(t, h, keys, declared(), anchorAdmin(), req{target: djKeyURL}).Body.String(), "Showing the newest 1,000 matches. Narrow the date range or add a filter.")
	mustContain(t, djKeyRec(t, h, keys, declared(), anchorAdmin(), req{target: djKeyURL, datastar: true}).Body.String(), `id="dj-key-notice"`, keyCapText)
}

func TestDispatchJobsKeyTab_DatesReachTheRead(t *testing.T) {
	h, keys := newDJHarness(), newDJKeys()
	djKeyRec(t, h, keys, declared(), anchorAdmin(), req{target: djKeyURL + "&from=2026-12-01T10:30&to=2026-12-02"})
	djKeyRec(t, h, keys, declared(), anchorAdmin(), req{target: djKeyURL})
	require.Len(t, keys.calls, 2)
	require.NotNil(t, keys.calls[0].q.Since)
	require.NotNil(t, keys.calls[0].q.Until)
	assert.True(t, keys.calls[0].q.Since.Equal(time.Date(2026, 12, 1, 10, 30, 0, 0, time.UTC)))
	assert.True(t, keys.calls[0].q.Until.Equal(time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)))
	assert.Nil(t, keys.calls[1].q.Since)
	assert.Nil(t, keys.calls[1].q.Until)
	assert.Nil(t, keys.calls[1].f.Since, "the dates bound the key match only; no 24 hour default window applies")
}

func TestDispatchJobsKeyTab_NoDeclaredKeys(t *testing.T) {
	h, keys := newDJHarness(), newDJKeys()
	body := djKeyRec(t, h, keys, fakeKeyDir{}, anchorAdmin(), req{target: djKeyURL}).Body.String()
	mustContain(t, body, `data-testid="key-none"`, `href="/ui/applications"`)
	mustNotContain(t, body, `data-testid="key-search"`, "djb_1")
	assert.Empty(t, keys.calls)
}

func TestDispatchJobsKeyTab_URLRoundTrips(t *testing.T) {
	in := "view=key&client=clt_1&key=order&value=A-1001&from=2026-12-01T10%3A30&statuses=FAILED&subscription=orders*"
	q := parseDJQuery(mustQuery(t, "/x?"+in))
	assert.Equal(t, keySearch{On: true, Client: "clt_1", Key: "order", Value: "A-1001"}, q.Key)
	assert.Equal(t, mustQuery(t, "/x?"+in), mustQuery(t, q.URL()))
	assert.Equal(t, q.URL(), parseDJQuery(mustQuery(t, q.URL())).URL())
	h := newDJHarness()
	live := djKeyRec(t, h, newDJKeys(), declared(), anchorAdmin(), req{target: "/ui/dispatch-jobs?" + in, datastar: true}).Body.String()
	mustContain(t, live, "history.replaceState", "view=key", "client=clt_1")
}

func TestKeyTab_AClientWithOneClientHasItPreselected(t *testing.T) {
	keys := newEvKeys()
	// clt_1 is the only active client the fake directory holds.
	body := serveMounted(t, clientUser(evViewPermTest, "clt_1"), req{target: "/ui/events?view=key"}, evKeyPage(newEvStore(), keys, declared())).Body.String()
	mustContain(t, body, `<option value="clt_1" selected`)
	assert.Empty(t, keys.calls, "preselecting a client reads nothing")
	h, djKeys := newDJHarness(), newDJKeys()
	mustContain(t, djKeyRec(t, h, djKeys, declared(), clientUser(djViewPerm, "clt_1"), req{target: "/ui/dispatch-jobs?view=key"}).Body.String(), `<option value="clt_1" selected`)
	assert.Empty(t, djKeys.calls)
}
