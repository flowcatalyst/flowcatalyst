package pages

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/event"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/timewindow"
	"github.com/flowcatalyst/flowcatalyst-go/internal/schemacodegen"
	"github.com/flowcatalyst/flowcatalyst-go/internal/ui/shell"
	"github.com/flowcatalyst/framework/go/ui/ds"
	"github.com/flowcatalyst/framework/go/ui/kit"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// EventStore is the slice of the event repository the page reads (the
// SPA's GET /api/events, /{id} and /filter-options).
type EventStore interface {
	FindWithFilters(ctx context.Context, p event.FilterParams) ([]event.Event, error)
	FindByID(ctx context.Context, id string) (*event.Event, error)
	DistinctValues(ctx context.Context, column string, limit int, accessibleClientIDs *[]string) ([]string, error)
	// ContextByID reads the context data from the write table (the
	// projection has none), as GET /api/events/{id} does.
	ContextByID(ctx context.Context, id string) ([]event.ContextEntry, error)
}

// EventKeySearch is the slice of the event repository the Find by key tab
// reads (event.Repository.FindByKey).
type EventKeySearch interface {
	FindByKey(ctx context.Context, q event.KeyQuery, accessibleClientIDs *[]string, filters event.FilterParams) (event.KeyResult, error)
}

// Events is the events page (/ui/events), mirroring the SPA's EventListPage
// and EventDetailDrawer: a read-only firehose list with the API's checks
// (event:view, SQL tenant scoping, per-event client access on the drawer).
type Events struct {
	Events  EventStore
	Clients ClientStore
	Shell   *shell.Shell
	// Now is the clock the time window is cut from (nil: time.Now).
	Now func() time.Time
	// ReadLimit is how long a table read may run before it is stopped and
	// refused as too broad (boundedRead); zero is listReadLimit.
	ReadLimit time.Duration
	// Keys and KeyDefs give the Find by key tab (the declared keys are read
	// through KeyDefs; KeyApps confines a caller bound to some applications to
	// their keys). The tab is offered only when both Keys and KeyDefs are set.
	Keys    EventKeySearch
	KeyDefs KeyDirectory
	KeyApps ApplicationStore

	// facetCache holds the distinct event types (firehose.go).
	facetCache distinctCache
}

const (
	evPath   = "/ui/events"
	evFormID = "ev-list"

	evDrawerID  = "ev-drawer"
	evDrawerSig = "selEv"

	evViewPerm = "platform:messaging:event:view"

	evLiveGet = "@get('/ui/events', {contentType: 'form'})"
	// evWindowID is the window bar; evWindowGet reads the toolbar form from the
	// bar, whose inputs sit outside it.
	evWindowID  = "ev-window"
	evWindowGet = "@get('/ui/events', {contentType: 'form', selector: '#" + evFormID + "'})"
	// evKeyID is the Find by key form's element id prefix.
	evKeyID = "ev-key"

	// Facets: the SPA's URL keys.
	evFacetClients = "clients"
	evFacetApps    = "applications"
	evFacetSubs    = "subdomains"
	evFacetAggs    = "aggregates"
	evFacetTypes   = "types"

	evDefaultSize = 200
)

var (
	evFacets = []string{evFacetClients, evFacetApps, evFacetSubs, evFacetAggs, evFacetTypes}
	evSizes  = []int{50, 100, 200, 500, 1000}

	evList = &listSpec{
		path: evPath, sortKeys: []string{"time"}, defaultDir: kit.SortDesc,
		statusOK: func(string) bool { return false }, facets: evFacets,
	}

	// eventIDPattern: event ids are untyped TSIDs (they may start with a
	// digit, so kit.ValidID does not fit); an id never enters an expression.
	eventIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

// Mount registers the page's routes (read-only: no POSTs).
func (h *Events) Mount(r chi.Router) {
	r.Get("/events", h.list)
	r.Get("/events/{id}", h.detail)
}

// ── URL state ──────────────────────────────────────────────────────────

// evQuery is one view of the list: the facets, the source search (q), the
// created-at range, the result size and the keyset position.
type evQuery struct {
	listQuery
	windowQuery
	Size  int
	After *event.ListCursor
	// Key is the Find by key view (Key.On); there the clients facet, the window
	// preset, the size and the keyset position do not apply.
	Key keySearch
}

func parseEvQuery(v url.Values) evQuery {
	q := evQuery{listQuery: parseListQuery(v, evList), windowQuery: parseWindowQuery(v), Size: evDefaultSize}
	if n, err := strconv.Atoi(v.Get("size")); err == nil && slices.Contains(evSizes, n) {
		q.Size = n
	}
	if at, id, ok := parseCursor(v.Get("after")); ok {
		q.After = &event.ListCursor{CreatedAt: at, ID: id}
	}
	if ks := parseKeySearch(v); ks.On {
		q.Key, q.After, q.Window, q.Size = ks, nil, "", evDefaultSize
		q.listQuery = q.withFacet(evFacetClients, nil)
	}
	return q
}

func (q evQuery) values() url.Values {
	v := q.listQuery.values()
	maps.Copy(v, q.windowQuery.values())
	if q.Size != evDefaultSize {
		v.Set("size", strconv.Itoa(q.Size))
	}
	if q.After != nil {
		v.Set("after", formatCursor(q.After.CreatedAt, q.After.ID))
	}
	maps.Copy(v, q.Key.values())
	return v
}

// URL is the canonical URL of this view.
func (q evQuery) URL() string { return encodeURL(evPath, q.values()) }

// keyClearURL is the Find by key view without its narrowing filters: the
// client, key, value and dates stay.
func (q evQuery) keyClearURL() string {
	clear := evQuery{Size: q.Size, Key: q.Key}
	clear.From, clear.To = q.From, q.To
	clear.spec, clear.Sort, clear.Dir = evList, q.Sort, q.Dir
	return clear.URL()
}

func (q evQuery) first() evQuery {
	q.After = nil
	return q
}

// clearURL keeps the size (table-toolbar.md: Clear All clears what the user
// typed and picked, the range included, as on the dispatch jobs page).
func (q evQuery) clearURL() string {
	clear := evQuery{Size: q.Size}
	clear.spec, clear.Sort, clear.Dir = evList, q.Sort, q.Dir
	return clear.URL()
}

// filtered reports whether search, a filter or a chosen range narrows the list.
func (q evQuery) filtered() bool {
	return q.listQuery.filtered() || q.Window != "" || q.custom()
}

// windowURL is this view with a window preset ("" is the default) and no
// chosen dates, from the first page.
func (q evQuery) windowURL(key string) string {
	next := q.first()
	next.Window, next.From, next.To = key, "", ""
	return next.URL()
}

func (q evQuery) filterParams() event.FilterParams {
	p := event.FilterParams{
		ClientIDs: q.facet(evFacetClients), Applications: q.facet(evFacetApps), Subdomains: q.facet(evFacetSubs),
		Aggregates: q.facet(evFacetAggs), Types: q.facet(evFacetTypes),
	}
	if q.Q != "" {
		source := q.Q
		p.Source = &source
	}
	return p
}

// evScope is the API's scopeFilters: a non-anchor sees its own clients'
// events and the client-less events of ordinary applications, not the
// platform's own client-less control-plane events.
func evScope(ac *auth.AuthContext, p event.FilterParams) event.FilterParams {
	if !ac.IsAnchor() {
		clients := ac.Clients
		p.AccessibleClientIDs = &clients
	}
	return p
}

// ── list ───────────────────────────────────────────────────────────────

type evRow struct {
	ID, ShortID, Href   string
	Type, Source        string
	Subject             string
	Client, ClientShort string
	Time                time.Time
}

type evView struct {
	Query       evQuery
	Rows        []evRow
	Facets      map[string][]kit.Option
	ClientNames map[string]string
	OlderHref   string
	Drawer      *evDetail
	// Window is the created_at window the list covers (the one the query
	// applied, defaulted or not); WindowText is the line shown for it.
	Window     timewindow.Window
	WindowText string
	// MaxDays is the widest range the page reads at once.
	MaxDays int
	// Tabs is set when the Find by key tab is offered; Key when it is the
	// view shown.
	Tabs *keyTabs
	Key  *keyPanel
}

func (h *Events) list(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ac := auth.FromContext(ctx)
	if err := auth.CanWritePermission(ac, evViewPerm); err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	view, err := h.listView(ctx, ac, parseEvQuery(r.URL.Query()))
	if err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	if ds.IsDatastar(r) {
		if err := view.patchList(ds.NewSSE(w, r)); err != nil {
			slog.DebugContext(ctx, "ui: events patch not delivered", "err", err)
		}
		return
	}
	h.renderPage(w, r, view)
}

func (h *Events) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

func (h *Events) renderPage(w http.ResponseWriter, r *http.Request, view evView) {
	h.Shell.Render(w, r, shell.Page{Title: "Events", Path: evPath}, evPage(view))
}

// patchList replaces the table (local times, see patchDjTable), patches
// the pager, the window bar, the toolbar's live parts and the summaries, and the address.
func (v evView) patchList(sse *ds.SSE) error {
	if v.Key != nil {
		return v.patchKey(sse)
	}
	errs := []error{
		sse.Patch(evTable(v), ds.WithMode(ds.ModeReplace)), sse.Patch(kit.CursorPager(v.pager())), sse.Patch(evWindowBar(v)),
		sse.Patch(kit.TableToolbarState(v.toolbar().State())),
	}
	for _, f := range evFacets {
		p := v.facetProps(f)
		errs = append(errs, sse.Patch(kit.MultiSelectSummary(p)))
		if f == evFacetSubs || f == evFacetAggs || f == evFacetTypes {
			errs = append(errs, sse.Patch(kit.MultiSelectOptions(p)))
		}
	}
	errs = append(errs, sse.ReplaceURL(v.Query.URL()))
	return errors.Join(errs...)
}

func (h *Events) keysOn() bool { return h.Keys != nil && h.KeyDefs != nil }

func (h *Events) listView(ctx context.Context, ac *auth.AuthContext, q evQuery) (evView, error) {
	if !h.keysOn() {
		q.Key = keySearch{}
	}
	v := evView{Query: q}
	if h.keysOn() {
		v.Tabs = &keyTabs{BrowseHref: evPath, KeyHref: encodeURL(evPath, keySearch{On: true}.values()), OnKey: q.Key.On}
	}
	cs, err := allClients(ctx, h.Clients)
	if err != nil {
		return evView{}, err
	}
	v.ClientNames = clientNames(cs)
	// The SPA's options: applications, subdomains and event types from the
	// API's filter-options (aggregates it leaves empty); here every level
	// comes from the distinct event types, narrowed by the levels chosen
	// above it, as on the dispatch jobs page.
	distinct, err := h.facetCache.get(ctx, h.Events.DistinctValues, distinctScope(ac), "type")
	if err != nil {
		return evView{}, err
	}
	levels := codeLevels(distinct["type"], q.facet(evFacetApps), q.facet(evFacetSubs), q.facet(evFacetAggs))
	v.Facets = map[string][]kit.Option{evFacetClients: clientFilterOptions(cs, ac)}
	for i, f := range []string{evFacetApps, evFacetSubs, evFacetAggs, evFacetTypes} {
		v.Facets[f] = plainOptions(levels[i])
	}
	for _, f := range evFacets {
		v.Facets[f] = withChosen(v.Facets[f], q.facet(f), v.ClientNames)
	}
	if q.Key.On {
		return h.keyView(ctx, ac, v, cs)
	}
	p := evScope(ac, q.filterParams())
	// One reading of the clock: a preset's since and the window's "now" must
	// agree, or a 7-day preset would read a moment over the 7-day maximum.
	now := h.now()
	p.Since, p.Until = q.bounds(now)
	p.Until = weekFrom(p.Since, p.Until, now, uiMaxWindowDays)
	// The read is held to a window: 24 hours unless a range is chosen, at most
	// the UI's week (the table is partitioned by created_at).
	p, win, err := event.EnforceWindow(p, now, uiMaxWindowDays)
	if err != nil {
		return evView{}, tooWide(err, uiMaxWindowDays)
	}
	v.Window, v.MaxDays, v.WindowText = win, uiMaxWindowDays, windowText(win, now)
	p.Limit, p.Cursor = q.Size, q.After
	// The table shows no data (the drawer reads its own event).
	p.WithoutData = true
	events, err := boundedRead(ctx, h.ReadLimit, func(ctx context.Context) ([]event.Event, error) {
		return h.Events.FindWithFilters(ctx, p)
	})
	if err != nil {
		return evView{}, readFailed(err, "find_with_filters failed")
	}
	for i := range events {
		v.Rows = append(v.Rows, toEvRow(&events[i]))
	}
	if len(events) == q.Size {
		last := events[len(events)-1]
		next := q
		next.After = &event.ListCursor{CreatedAt: last.CreatedAt, ID: last.ID}
		v.OlderHref = next.URL()
	}
	return v, nil
}

func evURL(id string) string { return evPath + "/" + url.PathEscape(id) }

// truncateID is the SPA's: ten characters and "...".
func truncateID(id string) string {
	if len(id) > 10 {
		return id[:10] + "..."
	}
	return id
}

func toEvRow(e *event.Event) evRow {
	row := evRow{
		ID: e.ID, ShortID: truncateID(e.ID), Href: evURL(e.ID), Type: e.Type, Source: e.Source,
		Subject: cmp.Or(e.Subject, "-"), Time: e.Time,
	}
	if c := ids.StringPtr(e.ClientID); c != nil && *c != "" {
		row.Client, row.ClientShort = *c, truncateID(*c)
	}
	return row
}

// ── drawer ─────────────────────────────────────────────────────────────

type evDetail struct {
	ID, Type                   string
	Application, Subdomain     string
	Aggregate, Source, Subject string
	Time, ProjectedAt          time.Time
	ClientID, MessageGroup     string
	Correlation, Causation     string
	Deduplication              string
	Data                       string
	Context                    []djKV
}

func (d evDetail) drawerProps() kit.DrawerProps {
	return kit.DrawerProps{ID: evDrawerID, Signal: evDrawerSig, Label: "Event", Size: kit.DrawerWide, Title: cmp.Or(d.Type, "Event"), Subtitle: d.ID}
}

// dataUnavailableText is what an event's drawer shows for data that could not
// be read from the payload store (docs/payload-offload-design.md, section 7).
const dataUnavailableText = "Unavailable: the data could not be read from the payload store."

// eventData is the drawer's data: formatData, or dataUnavailableText.
func eventData(e *event.Event) string {
	if e.DataUnavailable {
		return dataUnavailableText
	}
	return formatData(e.Data)
}

// formatData is the SPA's formatData: JSON pretty-printed (a JSON string
// holding JSON is parsed again), "-" for nothing.
func formatData(raw []byte) string {
	if len(raw) == 0 || string(raw) == "null" {
		return "-"
	}
	p, ok := schemacodegen.PrettyJSON(string(raw))
	if !ok {
		return string(raw)
	}
	// A JSON string: the SPA tries to parse its content as JSON.
	if strings.HasPrefix(strings.TrimSpace(string(raw)), `"`) {
		if s, err := strconv.Unquote(strings.TrimSpace(string(raw))); err == nil {
			if inner, ok := schemacodegen.PrettyJSON(s); ok {
				return inner
			}
			return s
		}
	}
	return p
}

func toEvDetail(e *event.Event) evDetail {
	d := evDetail{
		ID: e.ID, Type: e.Type, Application: cmp.Or(deref(e.Application), "-"), Subdomain: cmp.Or(deref(e.Subdomain), "-"),
		Aggregate: cmp.Or(deref(e.Aggregate), "-"), Source: e.Source, Subject: cmp.Or(e.Subject, "-"), Time: e.Time,
		MessageGroup: cmp.Or(deref(e.MessageGroup), "-"), Correlation: cmp.Or(deref(e.CorrelationID), "-"),
		Causation: cmp.Or(deref(e.CausationID), "-"), Deduplication: cmp.Or(e.DeduplicationID, "-"), Data: eventData(e),
	}
	if c := ids.StringPtr(e.ClientID); c != nil {
		d.ClientID = *c
	}
	if e.ProjectedAt != nil {
		d.ProjectedAt = *e.ProjectedAt
	}
	for _, c := range e.Context {
		d.Context = append(d.Context, djKV{Key: c.Key, Value: c.Value})
	}
	return d
}

func (h *Events) detail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ac := auth.FromContext(ctx)
	if err := auth.CanWritePermission(ac, evViewPerm); err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	id := chi.URLParam(r, "id")
	if !eventIDPattern.MatchString(id) {
		h.Shell.Fail(w, r, httperror.NotFound("Event", id))
		return
	}
	e, err := h.Events.FindByID(ctx, id)
	if err != nil {
		h.Shell.Fail(w, r, usecase.Internal("REPO", "find_by_id failed", err))
		return
	}
	if e == nil {
		h.Shell.Fail(w, r, httperror.NotFound("Event", id))
		return
	}
	// The API's per-event check: a client's event needs access to that
	// client; the platform's own client-less control-plane events are for an
	// anchor only.
	if c := ids.StringPtr(e.ClientID); c != nil && !ac.CanAccessClient(*c) {
		h.Shell.Fail(w, r, httperror.Forbidden("No access to this event"))
		return
	}
	if !ac.IsAnchor() && event.IsPlatformControlPlane(e) {
		h.Shell.Fail(w, r, httperror.NotFound("Event", id))
		return
	}
	if len(e.Context) == 0 {
		if e.Context, err = h.Events.ContextByID(ctx, e.ID); err != nil {
			h.Shell.Fail(w, r, usecase.Internal("REPO", "context_by_id failed", err))
			return
		}
	}
	d := toEvDetail(e)
	if ds.IsDatastar(r) {
		sse := ds.NewSSE(w, r)
		if err := errors.Join(
			sse.Patch(evDrawerContent(d), ds.Inner("#"+evDrawerID)),
			sse.Patch(evDrawerBody(d), ds.WithMode(ds.ModeReplace)),
			sse.PatchSignals(map[string]any{evDrawerSig: d.ID}),
			sse.Focus(evDrawerID+"-title"),
		); err != nil {
			slog.DebugContext(ctx, "ui: event drawer patch not delivered", "err", err)
		}
		return
	}
	view, err := h.listView(ctx, ac, parseEvQuery(nil))
	if err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	view.Drawer = &d
	h.renderPage(w, r, view)
}
