package pages

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/audit"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
	djops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob/operations"
	dispatchprocessing "github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob/processing"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjobdescriptor"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/go-sdk/usecase"
)

type fakeDJStore struct {
	jobs     []dispatchjob.DispatchJob
	attempts map[string][]dispatchjob.Attempt
	params   []dispatchjob.FilterParams
	// scopes records each DistinctValues tenant scope ("*" for none).
	scopes []string
	// sinces records each DistinctValues since bound.
	sinces []*time.Time
	// resolved records each ResolveRefs input.
	resolved   []dispatchjob.FilterParams
	resolveErr error
}

func (f *fakeDJStore) FindWithFilters(_ context.Context, p dispatchjob.FilterParams) ([]dispatchjob.DispatchJob, error) {
	f.params = append(f.params, p)
	var out []dispatchjob.DispatchJob
	for _, j := range f.jobs {
		if len(p.Statuses) > 0 && !slices.Contains(p.Statuses, string(j.Status)) {
			continue
		}
		if p.AccessibleClientIDs != nil && j.ClientID != nil && !slices.Contains(*p.AccessibleClientIDs, *j.ClientID) {
			continue
		}
		if p.MessageGroup != nil && deref(j.MessageGroup) != *p.MessageGroup {
			continue
		}
		if p.Cursor != nil && (j.CreatedAt.After(p.Cursor.CreatedAt) || (j.CreatedAt.Equal(p.Cursor.CreatedAt) && j.ID >= p.Cursor.ID)) {
			continue
		}
		out = append(out, j)
	}
	return out[:min(len(out), p.Limit)], nil
}

// ResolveRefs marks the references as resolved by recording the params it saw;
// the fake does no lookup.
func (f *fakeDJStore) ResolveRefs(_ context.Context, p dispatchjob.FilterParams) (dispatchjob.FilterParams, error) {
	f.resolved = append(f.resolved, p)
	return p, f.resolveErr
}

func (f *fakeDJStore) FindByID(_ context.Context, id string) (*dispatchjob.DispatchJob, error) {
	for i := range f.jobs {
		if f.jobs[i].ID == id {
			j := f.jobs[i]
			return &j, nil
		}
	}
	return nil, nil
}

// ResolvePayloadForView: the fake's jobs carry their payload already.
func (f *fakeDJStore) ResolvePayloadForView(context.Context, *dispatchjob.DispatchJob) {}

func (f *fakeDJStore) FindByIDs(_ context.Context, ids []string) ([]dispatchjob.DispatchJob, error) {
	var out []dispatchjob.DispatchJob
	for _, j := range f.jobs {
		if slices.Contains(ids, j.ID) {
			out = append(out, j)
		}
	}
	return out, nil
}

func (f *fakeDJStore) AttemptsByJob(_ context.Context, id string) ([]dispatchjob.Attempt, error) {
	return f.attempts[id], nil
}

func (f *fakeDJStore) DistinctValues(_ context.Context, column string, _ int, scope *[]string, since, _ *time.Time) ([]string, error) {
	f.scopes = append(f.scopes, distinctScopeKey(scope))
	f.sinces = append(f.sinces, since)
	switch column {
	case "status":
		return []string{"COMPLETED", "FAILED", "PENDING"}, nil
	case "code":
		return []string{"orders:billing:invoice:created", "orders:billing:invoice:paid", "orders:shipping:parcel:sent", "crm:contacts:person:updated"}, nil
	}
	return nil, nil
}

type fakeDJOps struct {
	requeued  [][]string
	redrives  []bool // each requeue's redrive flag
	inflights []bool // each requeue's in-flight consent
	byRedrive []bool // each by-filter run's redrive flag
	requeue   RequeueResult
	previews  []dispatchjob.FilterParams
	byFilter  []dispatchjob.FilterParams
	confirms  []int64
	summary   djops.MatchSummary
	result    djops.ResendByFilterResult
	err       error
	planned   []string
	edits     []string // "id|payload|contentType"
	cancels   []string
	completes []string
	// cancelMany records each ignore-by-ids run; cancelled overrides its result.
	cancelMany [][]string
	cancelled  CancelResult
}

func (o *fakeDJOps) CancelMany(_ context.Context, ids []string) (CancelResult, error) {
	o.cancelMany = append(o.cancelMany, ids)
	if o.cancelled != (CancelResult{}) {
		return o.cancelled, o.err
	}
	return CancelResult{Cancelled: len(ids)}, o.err
}

func (o *fakeDJOps) Cancel(_ context.Context, id string) error {
	o.cancels = append(o.cancels, id)
	return o.err
}

func (o *fakeDJOps) Complete(_ context.Context, id string) error {
	o.completes = append(o.completes, id)
	return o.err
}

func (o *fakeDJOps) EditPayload(_ context.Context, id, payload string, contentType *string) error {
	ct := "<kept>"
	if contentType != nil {
		ct = *contentType
	}
	o.edits = append(o.edits, id+"|"+payload+"|"+ct)
	return o.err
}

func (o *fakeDJOps) Requeue(_ context.Context, ids []string, opts RequeueOptions) (RequeueResult, error) {
	o.requeued = append(o.requeued, ids)
	o.redrives = append(o.redrives, opts.Redrive)
	o.inflights = append(o.inflights, opts.InFlight)
	if o.requeue != (RequeueResult{}) {
		return o.requeue, o.err
	}
	return RequeueResult{Requeued: len(ids)}, o.err
}

func (o *fakeDJOps) Preview(_ context.Context, f dispatchjob.FilterParams) (djops.MatchSummary, error) {
	o.previews = append(o.previews, f)
	return o.summary, nil
}

func (o *fakeDJOps) RequeueByFilter(_ context.Context, f dispatchjob.FilterParams, confirm int64, redrive bool) (djops.ResendByFilterResult, error) {
	o.byFilter = append(o.byFilter, f)
	o.byRedrive = append(o.byRedrive, redrive)
	o.confirms = append(o.confirms, confirm)
	return o.result, o.err
}

func (o *fakeDJOps) Plan(_ context.Context, j *dispatchjob.DispatchJob) (*dispatchprocessing.DeliveryPlan, error) {
	o.planned = append(o.planned, j.ID)
	return &dispatchprocessing.DeliveryPlan{
		Request: &dispatchjob.RequestSummary{SignedBy: "orders-sa", Signature: true, Target: "https://hooks.example.com/in"},
		Headers: map[string]string{"X-FlowCatalyst-Timestamp": "1700000000", "X-FlowCatalyst-Signature": "sig<1>", "Authorization": "Bearer ••••••"},
		Body:    `{"a":1}`,
	}, nil
}

var djBase = time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)

func djJob(id, code string, status common.DispatchStatus, client string, minutesAgo int) dispatchjob.DispatchJob {
	j := dispatchjob.DispatchJob{
		ID: id, Code: code, Status: status, TargetURL: "https://hooks.example.com/in", Mode: common.DispatchImmediate,
		MaxRetries: 3, AttemptCount: 1, CreatedAt: djBase.Add(-time.Duration(minutesAgo) * time.Minute),
	}
	if client != "" {
		j.ClientID = &client
	}
	return j
}

type djHarness struct {
	store *fakeDJStore
	ops   *fakeDJOps
	// subs, conns and audit are wired into the page only when a test sets them.
	subs  *fakeSubs
	conns *fakeConns
	audit *fakeDJAudit
	// labels names the jobs when a test sets it.
	labels dispatchjobdescriptor.Labeler
}

type fakeDJAudit struct {
	rows   []audit.Log
	err    error
	filter []audit.FilterParams
}

func (f *fakeDJAudit) FindWithFilters(_ context.Context, p audit.FilterParams) ([]audit.Log, error) {
	f.filter = append(f.filter, p)
	return f.rows, f.err
}

// wire adds the optional dependencies the test set.
func (h *djHarness) wire(page *DispatchJobs) *DispatchJobs {
	if h.subs != nil {
		page.Subs = h.subs
	}
	if h.conns != nil {
		page.Connections = h.conns
	}
	if h.audit != nil {
		page.Audit = h.audit
	}
	page.Labels = h.labels
	return page
}

func newDJHarness() *djHarness {
	desc, group, payload, lastErr := "Notify <billing>", "order-42", `{"z":1,"order":42,"note":"<b>"}`, "HTTP 500"
	failed := djJob("djb_1", "orders:billing:invoice:created", common.DispatchFailed, "clt_1", 1)
	failed.Descriptor, failed.MessageGroup, failed.Payload, failed.LastError = &desc, &group, &payload, &lastErr
	failed.Metadata = []dispatchjob.Metadata{{Key: "tenant", Value: "acme-long-tenant-name"}, {Key: "region", Value: "eu"}}
	code500, code200, body := 500, 200, `{"error":"boom"}`
	errMsg := "subscriber said no"
	return &djHarness{
		store: &fakeDJStore{
			jobs: []dispatchjob.DispatchJob{
				failed,
				djJob("djb_2", "orders:shipping:parcel:sent", common.DispatchCompleted, "", 2),
				djJob("djb_3", "crm:contacts:person:updated", common.DispatchPending, "clt_2", 3),
			},
			attempts: map[string][]dispatchjob.Attempt{"djb_1": {
				{
					AttemptNumber: 1, AttemptedAt: djBase.Add(-50 * time.Second), ResponseCode: &code500, ResponseBody: &body, ErrorMessage: &errMsg,
					Request: &dispatchjob.RequestSummary{SignedBy: "orders-sa", Signature: true, Timestamp: "1700000000", Headers: []string{"Content-Type", "X-FlowCatalyst-Signature"}},
				},
				{AttemptNumber: 1, AttemptedAt: djBase.Add(-10 * time.Second), ResponseCode: &code200},
			}},
		},
		ops: &fakeDJOps{summary: djops.MatchSummary{Count: 12, Eligible: 9, ByStatus: map[string]int64{"FAILED": 10, "ERROR": 2}}},
	}
}

func (h *djHarness) rec(t *testing.T, ac *auth.AuthContext, q req) *httptest.ResponseRecorder {
	t.Helper()
	page := &DispatchJobs{
		Jobs: h.store, Ops: h.ops, Clients: newCliHarness().store, Shell: shellForTest(),
		ClientIdentifier: func(_ context.Context, id string) (string, bool) {
			return map[string]string{"clt_1": "acme"}[id], id == "clt_1"
		},
	}
	return serveMounted(t, ac, q, h.wire(page))
}

func (h *djHarness) do(t *testing.T, ac *auth.AuthContext, q req) string {
	t.Helper()
	return h.rec(t, ac, q).Body.String()
}

func TestDispatchJobQueryRoundTrip(t *testing.T) {
	v := url.Values{
		"statuses": {"FAILED", "ERROR"}, "clients": {"clt_1"}, "codes": {"a:b:c:d"}, "q": {"orders"}, "group": {"g 1"},
		"from": {"2026-10-01"}, "to": {"2026-10-03"}, "size": {"500"}, "dir": {"asc"}, "after": {"1759665600000000.djb_9"},
	}
	q := parseDJQuery(v)
	if q.Size != 500 || q.Dir != "asc" || q.After == nil || q.After.ID != "djb_9" || !q.After.CreatedAt.Equal(time.Date(2025, 10, 5, 12, 0, 0, 0, time.UTC)) {
		t.Fatalf("parsed %+v", q)
	}
	again := parseDJQuery(mustQuery(t, q.URL()))
	if !reflect.DeepEqual(again.values(), q.values()) {
		t.Errorf("round trip: %s vs %s", again.URL(), q.URL())
	}
	p := q.filterParams()
	if *p.Since != time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC) || *p.Until != time.Date(2026, 10, 4, 0, 0, 0, 0, time.UTC) ||
		*p.Source != "orders" || *p.MessageGroup != "g 1" || strings.Join(p.Statuses, ",") != "FAILED,ERROR" || p.Cursor != nil {
		t.Errorf("params %+v", p)
	}
	// The filter alone (what requeue-by-filter acts on) drops size, sort and position.
	if f := q.filterValues(); f.Has("size") || f.Has("after") || f.Has("dir") || f.Get("group") != "g 1" {
		t.Errorf("filter values %v", f)
	}
	junk := parseDJQuery(url.Values{"from": {"yesterday"}, "size": {"7"}, "after": {"nope"}, "dir": {"sideways"}})
	if junk.From != "" || junk.Size != djDefaultSize || junk.After != nil || junk.Dir != "desc" || junk.URL() != djPath {
		t.Errorf("junk %+v → %s", junk, junk.URL())
	}
}

func TestDispatchJobsList(t *testing.T) {
	h := newDJHarness()
	body := h.do(t, anchorAdmin(), req{target: "/ui/dispatch-jobs"})
	mustContain(t, body, "<title>Dispatch Jobs · FlowCatalyst</title>", `<h1 class="sr-only">Dispatch Jobs</h1>`,
		"Notify &lt;billing&gt;", ">acme<", ">platform<", `title="Client id (identifier not resolved)">clt_2<`,
		`title="Filter by group order-42"`, "tenant=acme-long-ten…", "tenant: acme-long-tenant-name\nregion: eu",
		`datetime="2026-10-05T11:59:00Z"`, "Showing 3 dispatch jobs (newest first)", `name="size"`, `<option value="200" selected>`,
		`href="/ui/dispatch-jobs/requeue-by-filter"`, `href="/ui/dispatch-jobs/requeue-errors"`, `form="dj-selection"`,
		`data-action="/ui/dispatch-jobs/djb_1/requeue"`, `id="dj-filter-applications-field"`, `value="orders"`, `value="crm"`, `id="dj-window-from"`)
	// Group link: the first page narrowed to the group, re-rendering the toolbar.
	mustContain(t, body, `href="/ui/dispatch-jobs?group=order-42"`)

	// No view permission: refused.
	if rec := h.rec(t, connUser("platform:messaging:event:view"), req{target: "/ui/dispatch-jobs"}); rec.Code != http.StatusForbidden {
		t.Errorf("no permission: %d", rec.Code)
	}

	// A client user: SQL scoping to its tenants (plus platform jobs).
	scoped := &auth.AuthContext{PrincipalID: "p", Scope: auth.ScopeClient, Clients: []string{"clt_1"}, Roles: []string{"r"}, Permissions: []string{djViewPerm}, PrincipalType: auth.PrincipalTypeUser}
	own := h.do(t, scoped, req{target: "/ui/dispatch-jobs"})
	mustContain(t, own, "djb_1", "djb_2")
	mustNotContain(t, own, "djb_3", ">Globex<")
	if p := h.store.params[len(h.store.params)-1]; p.AccessibleClientIDs == nil || strings.Join(*p.AccessibleClientIDs, ",") != "clt_1" {
		t.Errorf("scoping %+v", p.AccessibleClientIDs)
	}
	// The facet values are scoped the same way (bug 18), cached per scope.
	if !slices.Contains(h.store.scopes, "c:clt_1") {
		t.Errorf("facet scopes %v: the client user's statuses and codes were not scoped", h.store.scopes)
	}

	// Live filter: table, pager, summaries and the dependent options; the URL.
	live := h.do(t, anchorAdmin(), req{target: "/ui/dispatch-jobs?statuses=FAILED&applications=orders&size=50", datastar: true})
	mustContain(t, live, "djb_1", `id="dj-filter-statuses-summary" class="fc-multiselect-summary">FAILED<`,
		`id="dj-filter-subdomains-options"`, `value="billing"`, `value="shipping"`, "history.replaceState",
		"data: mode replace\ndata: elements <div id=\"dj-table\"")
	mustNotContain(t, live, "djb_3", `value="contacts"`, `id="dj-list"`)
	full := h.do(t, anchorAdmin(), req{target: "/ui/dispatch-jobs?group=order-42", datastar: true, headers: map[string]string{djToolbarHeader: "full"}})
	mustContain(t, full, `id="dj-list"`, `id="dj-group"`, `value="order-42"`)
}

// A dispatch job's id is an untyped TSID, and the ones made now start with a
// digit: the row still links to its drawer, and the drawer opens, as a live
// fetch and as a whole page (whose signals carry the id).
func TestDispatchJobWithADigitLeadingID(t *testing.T) {
	h := newDJHarness()
	const id = "6GRSCM02H2KF8"
	h.store.jobs = append(h.store.jobs, djJob(id, "orders:billing:invoice:created", common.DispatchFailed, "", 5))
	list := h.do(t, anchorAdmin(), req{target: "/ui/dispatch-jobs"})
	mustContain(t, list, `href="/ui/dispatch-jobs/`+id+`"`, "View payload and attempts")

	live := h.do(t, anchorAdmin(), req{target: "/ui/dispatch-jobs/" + id, datastar: true})
	mustContain(t, live, "orders:billing:invoice:created", `action="/ui/dispatch-jobs/`+id+`/requeue"`)
	page := h.do(t, anchorAdmin(), req{target: "/ui/dispatch-jobs/" + id})
	mustContain(t, page, `<aside id="dj-drawer"`, "&#39;"+id+"&#39;")
}

func TestDispatchJobsCursorPaging(t *testing.T) {
	h := newDJHarness()
	body := h.do(t, anchorAdmin(), req{target: "/ui/dispatch-jobs?size=50"})
	mustContain(t, body, `aria-disabled="true"`)
	// Fill a page: 50 jobs, one minute apart.
	for i := range 60 {
		h.store.jobs = append(h.store.jobs, djJob("djb_x"+strconv.Itoa(100+i), "a:b:c:d", common.DispatchPending, "", 10+i))
	}
	first := h.do(t, anchorAdmin(), req{target: "/ui/dispatch-jobs?size=50"})
	last := h.store.jobs[49]
	older := "/ui/dispatch-jobs?after=" + strconv.FormatInt(last.CreatedAt.UnixMicro(), 10) + ".djb_x146&amp;size=50"
	mustContain(t, first, older, "All 50 jobs on this page are selected.")
	second := h.do(t, anchorAdmin(), req{target: "/ui/dispatch-jobs?size=50&after=" + strconv.FormatInt(last.CreatedAt.UnixMicro(), 10) + ".djb_x146"})
	mustContain(t, second, "djb_x147", "Showing 13 dispatch jobs (newest first), an older page", `href="/ui/dispatch-jobs?size=50"`)
	mustNotContain(t, second, "djb_x146<", "All 13 jobs")
}

func TestDispatchJobDrawerAndSign(t *testing.T) {
	h := newDJHarness()
	body := h.do(t, anchorAdmin(), req{target: "/ui/dispatch-jobs/djb_1", datastar: true})
	mustContain(t, body, "Notify &lt;billing&gt;", "orders:billing:invoice:created", "1 / 3", "HTTP 500", "&#34;order&#34;: 42",
		"#2", "#1", "signed by orders-sa", "Content-Type, X-FlowCatalyst-Signature", "subscriber said no", "&#34;error&#34;: &#34;boom&#34;",
		`action="/ui/dispatch-jobs/djb_1/sign"`, `action="/ui/dispatch-jobs/djb_1/requeue"`, "tenant", "acme-long-tenant-name")
	// The payload as the SPA's formatJson shows it: key order kept, < not escaped as \u003c.
	page := h.do(t, anchorAdmin(), req{target: "/ui/dispatch-jobs/djb_1"})
	mustContain(t, page, "&#34;z&#34;: 1,\n  &#34;order&#34;: 42,\n  &#34;note&#34;: &#34;&lt;b&gt;&#34;", `<aside id="dj-drawer"`)
	// Latest attempt first.
	if strings.Index(body, ">#2<") > strings.Index(body, ">#1<") {
		t.Error("attempts not latest-first")
	}

	viewer := connUser(djViewPerm)
	noSign := h.do(t, viewer, req{target: "/ui/dispatch-jobs/djb_1", datastar: true})
	mustNotContain(t, noSign, "/sign")
	if rec := h.rec(t, viewer, req{method: http.MethodPost, target: "/ui/dispatch-jobs/djb_1/sign", datastar: true, form: url.Values{}}); rec.Code == http.StatusOK && len(h.ops.planned) > 0 {
		t.Error("signed without the raw-view permission")
	}
	sign := h.do(t, operatorAdmin(), req{method: http.MethodPost, target: "/ui/dispatch-jobs/djb_1/sign", datastar: true, form: url.Values{}})
	mustContain(t, sign, "Delivery as it would go out now", "https://hooks.example.com/in", "--timestamp=&#39;1700000000&#39; --signature=&#39;sig&lt;1&gt;&#39;",
		`id="dj-plan-h-1"`, "Copy X-FlowCatalyst-Signature", "data: selector #dj-drawer-plan")
	mustNotContain(t, sign, "Copy Authorization")

	// Another tenant's job: the per-job scope check refuses it.
	scoped := &auth.AuthContext{PrincipalID: "p", Scope: auth.ScopeClient, Clients: []string{"clt_1"}, Roles: []string{"r"}, Permissions: []string{djViewPerm}, PrincipalType: auth.PrincipalTypeUser}
	if rec := h.rec(t, scoped, req{target: "/ui/dispatch-jobs/djb_3"}); rec.Code != http.StatusForbidden {
		t.Errorf("other tenant's job: %d", rec.Code)
	}
}

func TestDispatchJobsRequeue(t *testing.T) {
	h := newDJHarness()
	sel := h.do(t, anchorAdmin(), req{
		method: http.MethodPost, target: "/ui/dispatch-jobs/requeue", datastar: true, multipart: true,
		referer: "http://example.com/ui/dispatch-jobs?statuses=FAILED", form: url.Values{"ids": {"djb_1", "djb_3", "djb_1"}, "drawer": {"djb_3"}},
	})
	mustContain(t, sel, "2 dispatch jobs reset to PENDING", "data: selector #dj-drawer\n", "djSel")
	if got := h.ops.requeued[0]; strings.Join(got, ",") != "djb_1,djb_3" {
		t.Errorf("requeued %v", got)
	}
	one := h.do(t, anchorAdmin(), req{method: http.MethodPost, target: "/ui/dispatch-jobs/djb_3/requeue", datastar: true, form: url.Values{"drawer": {""}}})
	mustContain(t, one, "1 dispatch job reset to PENDING")
	mustNotContain(t, one, "selector #dj-drawer\n")
	native := h.rec(t, anchorAdmin(), req{method: http.MethodPost, target: "/ui/dispatch-jobs/djb_3/requeue", form: url.Values{}, referer: "http://example.com/ui/dispatch-jobs?size=50"})
	if native.Code != http.StatusSeeOther || native.Header().Get("Location") != "/ui/dispatch-jobs?size=50" {
		t.Errorf("native requeue: %d %s", native.Code, native.Header().Get("Location"))
	}
	if rec := h.rec(t, connUser("platform:messaging:event:view"), req{method: http.MethodPost, target: "/ui/dispatch-jobs/djb_2/requeue", datastar: true, form: url.Values{}}); len(h.ops.requeued) != 3 {
		t.Errorf("requeued without permission (%d)", rec.Code)
	}
}

// "Ignore selected" asks first (step ""), runs on step=confirm with the deduped
// ids, and needs dispatch-job:cancel.
func TestDispatchJobsIgnoreSelected(t *testing.T) {
	h := newDJHarness()
	list := h.do(t, anchorAdmin(), req{target: "/ui/dispatch-jobs"})
	mustContain(t, list, "Ignore selected", `formaction="/ui/dispatch-jobs/cancel"`, "Mark the selected unfinished or FAILED jobs CANCELLED")

	// Step one: djb_1 FAILED and djb_3 PENDING are ignorable, djb_2 COMPLETED is not.
	ids := url.Values{"ids": {"djb_1", " djb_1", "djb_2", "djb_3", ""}, "drawer": {"djb_1"}}
	ask := h.do(t, anchorAdmin(), req{method: http.MethodPost, target: "/ui/dispatch-jobs/cancel", datastar: true, form: ids})
	mustContain(t, ask, "Ignore 2 jobs?", "They are marked CANCELLED", "1 selected job is already finished",
		`name="step" value="confirm"`, `name="ids" value="djb_3"`, "Keep them", "Ignore 2 jobs")
	if len(h.ops.cancelMany) != 0 {
		t.Fatalf("asking ignored jobs: %v", h.ops.cancelMany)
	}
	one := h.do(t, anchorAdmin(), req{method: http.MethodPost, target: "/ui/dispatch-jobs/cancel", datastar: true, form: url.Values{"ids": {"djb_3"}}})
	mustContain(t, one, "Ignore this job?")
	mustNotContain(t, one, "selected jobs are already")
	none := h.rec(t, anchorAdmin(), req{method: http.MethodPost, target: "/ui/dispatch-jobs/cancel", form: url.Values{"ids": {"djb_2"}}})
	if none.Code != http.StatusBadRequest || len(h.ops.cancelMany) != 0 {
		t.Errorf("nothing ignorable: %d, %v", none.Code, h.ops.cancelMany)
	}

	// Step two.
	ids.Set("step", "confirm")
	h.ops.cancelled = CancelResult{Cancelled: 2, Skipped: 1}
	run := h.do(t, anchorAdmin(), req{method: http.MethodPost, target: "/ui/dispatch-jobs/cancel", datastar: true, multipart: true, form: ids})
	if len(h.ops.cancelMany) != 1 || strings.Join(h.ops.cancelMany[0], ",") != "djb_1,djb_2,djb_3" {
		t.Fatalf("ignored %v", h.ops.cancelMany)
	}
	mustContain(t, run, "2 jobs ignored", "2 dispatch jobs marked CANCELLED. 1 left as they were: already finished.", "dj-ignore", `id="dj-table"`)
	h.ops.cancelled = CancelResult{Skipped: 3}
	mustContain(t, h.do(t, anchorAdmin(), req{method: http.MethodPost, target: "/ui/dispatch-jobs/cancel", datastar: true, form: ids}), "Nothing ignored")

	native := h.rec(t, anchorAdmin(), req{method: http.MethodPost, target: "/ui/dispatch-jobs/cancel", form: ids, referer: "http://example.com/ui/dispatch-jobs?size=50"})
	if native.Code != http.StatusSeeOther || native.Header().Get("Location") != "/ui/dispatch-jobs?size=50" {
		t.Errorf("native ignore: %d %s", native.Code, native.Header().Get("Location"))
	}

	// Without dispatch-job:cancel: no button, no dialog, no run.
	before := len(h.ops.cancelMany)
	viewer := connUser(djViewPerm, "platform:messaging:dispatch-job:requeue")
	mustNotContain(t, h.do(t, viewer, req{target: "/ui/dispatch-jobs"}), "Ignore selected")
	if rec := h.rec(t, viewer, req{method: http.MethodPost, target: "/ui/dispatch-jobs/cancel", form: ids}); rec.Code != http.StatusForbidden || len(h.ops.cancelMany) != before {
		t.Errorf("ignored without permission (%d)", rec.Code)
	}
	// A canceller who cannot requeue still gets the selection form and the button.
	canceller := connUser(djViewPerm, djCancelPerm)
	mustContain(t, h.do(t, canceller, req{target: "/ui/dispatch-jobs"}), "Ignore selected", `id="dj-selection"`)
	mustNotContain(t, h.do(t, canceller, req{target: "/ui/dispatch-jobs"}), "Requeue selected")
}

// The drawer offers Cancel job for a PENDING job (and for FAILED), not COMPLETED.
func TestDispatchJobDrawerCancelPending(t *testing.T) {
	h := newDJHarness()
	mustContain(t, h.do(t, anchorAdmin(), req{target: "/ui/dispatch-jobs/djb_3", datastar: true}), "Cancel job", `/ui/dispatch-jobs/djb_3/cancel`)
	mustNotContain(t, h.do(t, anchorAdmin(), req{target: "/ui/dispatch-jobs/djb_2", datastar: true}), "Cancel job")
}

func TestDispatchJobsRequeueByFilter(t *testing.T) {
	h := newDJHarness()
	dlg := h.do(t, anchorAdmin(), req{target: "/ui/dispatch-jobs/requeue-by-filter?statuses=FAILED&clients=clt_1&group=order-42&from=2026-10-01&to=2026-10-03&size=50", datastar: true})
	mustContain(t, dlg, "data: mode replace\n", `data: elements <div id="dj-dialog-slot">`)
	mustContain(t, dlg, "Requeue all matching jobs", ">Client<", "Acme &lt;Corp&gt;", ">Status<", "FAILED", ">Message group<", "order-42", "2026-10-01",
		"12 jobs</strong> match", "FAILED · 10", "ERROR · 2", "9 jobs</strong> can be requeued", "3 platform-scoped or outside your client access",
		`name="confirmCount" value="9"`, "Requeue 9 jobs",
		`action="/ui/dispatch-jobs/requeue-by-filter?clients=clt_1&amp;from=2026-10-01&amp;group=order-42&amp;statuses=FAILED&amp;to=2026-10-03"`)
	if p := h.ops.previews[0]; strings.Join(p.Statuses, ",") != "FAILED" || *p.MessageGroup != "order-42" || p.Since == nil || p.Limit != 0 {
		t.Errorf("preview params %+v", p)
	}

	h.ops.result = djops.ResendByFilterResult{Requeued: 9}
	run := h.do(t, anchorAdmin(), req{
		method: http.MethodPost, target: "/ui/dispatch-jobs/requeue-by-filter?statuses=FAILED&group=order-42", datastar: true, multipart: true,
		referer: "http://example.com/ui/dispatch-jobs?statuses=FAILED&group=order-42", form: url.Values{"confirmCount": {"9"}},
	})
	mustContain(t, run, "Requeued 9 jobs", "9 dispatch jobs reset to PENDING.", "dj-rbf")
	if h.ops.confirms[0] != 9 || strings.Join(h.ops.byFilter[0].Statuses, ",") != "FAILED" || *h.ops.byFilter[0].MessageGroup != "order-42" {
		t.Errorf("run %+v %v", h.ops.byFilter[0], h.ops.confirms)
	}

	h.ops.result = djops.ResendByFilterResult{Requeued: 10000, Remaining: 250}
	capped := h.do(t, anchorAdmin(), req{method: http.MethodPost, target: "/ui/dispatch-jobs/requeue-by-filter", datastar: true, form: url.Values{"confirmCount": {"10250"}}})
	mustContain(t, capped, "fc-flash-warn", "250 remain — run it again to continue.")

	h.ops.err = usecase.Conflict("FILTER_MATCH_CHANGED", "more match now")
	changed := h.do(t, anchorAdmin(), req{method: http.MethodPost, target: "/ui/dispatch-jobs/requeue-by-filter?statuses=FAILED", datastar: true, form: url.Values{"confirmCount": {"3"}}})
	mustContain(t, changed, "More jobs match than when you looked", `name="confirmCount" value="9"`)
	mustNotContain(t, changed, "fc-flash-error")

	bad := h.rec(t, anchorAdmin(), req{method: http.MethodPost, target: "/ui/dispatch-jobs/requeue-by-filter", datastar: true, form: url.Values{"confirmCount": {"lots"}}})
	if !bytes.Contains(bad.Body.Bytes(), []byte("fc-flash-error")) || len(h.ops.byFilter) != 3 {
		t.Errorf("a bad confirm count ran: %s", bad.Body.String())
	}

	// The error preset switches the list to the error statuses and asks.
	h.ops.err = nil
	preset := h.do(t, anchorAdmin(), req{target: "/ui/dispatch-jobs/requeue-errors?size=50", datastar: true})
	mustContain(t, preset, "statuses=FAILED&amp;statuses=ERROR", `id="dj-list"`, "Requeue all matching jobs", `value="ERROR" checked`)
	nofilter := h.do(t, anchorAdmin(), req{target: "/ui/dispatch-jobs/requeue-by-filter", datastar: true})
	mustContain(t, nofilter, "No filters — this matches every dispatch job you can see.")
}

func BenchmarkDispatchJobsTable(b *testing.B) {
	for _, n := range []int{200, 1000} {
		v := djView{Query: parseDJQuery(url.Values{"size": {strconv.Itoa(n)}})}
		h := newDJHarness()
		tmpl := h.store.jobs[0]
		for i := range n {
			j := tmpl
			j.ID = "djb_" + strconv.Itoa(100000+i)
			v.Rows = append(v.Rows, (&DispatchJobs{}).toRow(context.Background(), v.Query, &j, ""))
		}
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			var buf bytes.Buffer
			for b.Loop() {
				buf.Reset()
				if err := djTable(v).Render(context.Background(), &buf); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(buf.Len()), "bytes")
		})
	}
}

func TestDispatchJobsEditPayload(t *testing.T) {
	h := newDJHarness()
	// The editor is offered on a FAILED job (and PENDING), not on a COMPLETED one.
	failed := h.do(t, anchorAdmin(), req{target: "/ui/dispatch-jobs/djb_1", datastar: true})
	mustContain(t, failed, `action="/ui/dispatch-jobs/djb_1/payload"`, "Edit payload", `name="payload"`, `name="contentType"`)
	mustContain(t, h.do(t, anchorAdmin(), req{target: "/ui/dispatch-jobs/djb_3", datastar: true}), `action="/ui/dispatch-jobs/djb_3/payload"`)
	mustNotContain(t, h.do(t, anchorAdmin(), req{target: "/ui/dispatch-jobs/djb_2", datastar: true}), "/payload")

	save := h.do(t, anchorAdmin(), req{
		method: http.MethodPost, target: "/ui/dispatch-jobs/djb_1/payload", datastar: true,
		form: url.Values{"payload": {`{"fixed":true}`}, "contentType": {" application/json "}},
	})
	mustContain(t, save, "Payload saved", "data: selector #dj-drawer\n")
	if len(h.ops.edits) != 1 || h.ops.edits[0] != `djb_1|{"fixed":true}|application/json` {
		t.Errorf("edits %v", h.ops.edits)
	}
	// An empty content type keeps the job's.
	h.do(t, anchorAdmin(), req{method: http.MethodPost, target: "/ui/dispatch-jobs/djb_1/payload", datastar: true, form: url.Values{"payload": {"<a/>"}}})
	if h.ops.edits[1] != "djb_1|<a/>|<kept>" {
		t.Errorf("edits %v", h.ops.edits)
	}
	native := h.rec(t, anchorAdmin(), req{method: http.MethodPost, target: "/ui/dispatch-jobs/djb_1/payload", form: url.Values{"payload": {"{}"}}})
	if native.Code != http.StatusSeeOther || native.Header().Get("Location") != "/ui/dispatch-jobs/djb_1" {
		t.Errorf("native edit: %d %s", native.Code, native.Header().Get("Location"))
	}
	// Without the dispatch-job permission nothing is edited.
	before := len(h.ops.edits)
	if rec := h.rec(t, connUser("platform:messaging:event:view"), req{method: http.MethodPost, target: "/ui/dispatch-jobs/djb_1/payload", datastar: true, form: url.Values{"payload": {"{}"}}}); len(h.ops.edits) != before {
		t.Errorf("edited without permission (%d)", rec.Code)
	}
	// A refusal from the use case (not editable, invalid) is reported, not swallowed.
	h.ops.err = usecase.Conflict("NOT_EDITABLE", "dispatch job is COMPLETED")
	if rec := h.rec(t, anchorAdmin(), req{method: http.MethodPost, target: "/ui/dispatch-jobs/djb_2/payload", form: url.Values{"payload": {"{}"}}}); rec.Code != http.StatusConflict {
		t.Errorf("refused edit: %d", rec.Code)
	}
}

// A view with no dates is held to the last 24 hours, as the API's list is; dates
// the user chose are honoured; a range beyond the maximum is refused.
func TestDispatchJobsListIsWindowed(t *testing.T) {
	h := newDJHarness()
	h.do(t, anchorAdmin(), req{target: "/ui/dispatch-jobs"})
	p := h.store.params[len(h.store.params)-1]
	if p.Since == nil || time.Since(*p.Since) < 23*time.Hour || time.Since(*p.Since) > 25*time.Hour || p.Until != nil {
		t.Errorf("default window: since %v until %v", p.Since, p.Until)
	}

	h.do(t, anchorAdmin(), req{target: "/ui/dispatch-jobs?from=2026-10-01&to=2026-10-03"})
	p = h.store.params[len(h.store.params)-1]
	if p.Since == nil || *p.Since != time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC) || *p.Until != time.Date(2026, 10, 4, 0, 0, 0, 0, time.UTC) {
		t.Errorf("chosen window: since %v until %v", p.Since, p.Until)
	}

	n := len(h.store.params)
	rec := h.rec(t, anchorAdmin(), req{target: "/ui/dispatch-jobs?from=2020-01-01&to=2020-03-01"})
	if rec.Code != http.StatusBadRequest || len(h.store.params) != n {
		t.Errorf("a window beyond the maximum: %d (%d reads)", rec.Code, len(h.store.params)-n)
	}

	// A from alone, far back, is the week from it (weekFrom), not a refusal.
	h.do(t, anchorAdmin(), req{target: "/ui/dispatch-jobs?from=2020-01-01"})
	p = h.store.params[len(h.store.params)-1]
	if p.Since == nil || *p.Since != time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC) || p.Until == nil || *p.Until != time.Date(2020, 1, 8, 0, 0, 0, 0, time.UTC) {
		t.Errorf("a from alone, far back: since %v until %v, want the week from it", p.Since, p.Until)
	}

	// The requeue-by-filter preview and run carry the same window.
	h.do(t, anchorAdmin(), req{target: "/ui/dispatch-jobs/requeue-by-filter?statuses=FAILED", datastar: true})
	if p := h.ops.previews[len(h.ops.previews)-1]; p.Since == nil || time.Since(*p.Since) > 25*time.Hour {
		t.Errorf("preview window: %v", p.Since)
	}
	h.ops.result = djops.ResendByFilterResult{Requeued: 1}
	h.do(t, anchorAdmin(), req{
		method: http.MethodPost, target: "/ui/dispatch-jobs/requeue-by-filter?statuses=FAILED", datastar: true, form: url.Values{"confirmCount": {"1"}},
	})
	if p := h.ops.byFilter[len(h.ops.byFilter)-1]; p.Since == nil || time.Since(*p.Since) > 25*time.Hour {
		t.Errorf("run window: %v", p.Since)
	}
	dlg := h.do(t, anchorAdmin(), req{target: "/ui/dispatch-jobs/requeue-by-filter?statuses=FAILED", datastar: true})
	mustContain(t, dlg, "the last 24 hours: no dates chosen")
}

// Each write action has its own permission; view alone reads and shows no
// write button.
func TestDispatchJobsWritePermissions(t *testing.T) {
	h := newDJHarness()
	const (
		view    = "platform:messaging:dispatch-job:view"
		requeue = "platform:messaging:dispatch-job:requeue"
		edit    = "platform:messaging:dispatch-job:edit-payload"
	)
	viewer := connUser(view)
	list := h.do(t, viewer, req{target: "/ui/dispatch-jobs"})
	mustNotContain(t, list, "Requeue selected", "Requeue all matching", "Requeue — reset to PENDING")
	mustNotContain(t, h.do(t, viewer, req{target: "/ui/dispatch-jobs/djb_1", datastar: true}), "Edit payload", "/requeue")
	if rec := h.rec(t, viewer, req{method: http.MethodPost, target: "/ui/dispatch-jobs/djb_1/requeue", datastar: true, form: url.Values{}}); len(h.ops.requeued) != 0 {
		t.Errorf("view alone requeued (%d)", rec.Code)
	}
	h.rec(t, viewer, req{target: "/ui/dispatch-jobs/requeue-by-filter", datastar: true})
	h.rec(t, viewer, req{method: http.MethodPost, target: "/ui/dispatch-jobs/requeue-by-filter", datastar: true, form: url.Values{"confirmCount": {"1"}}})
	if len(h.ops.previews) != 0 || len(h.ops.byFilter) != 0 {
		t.Error("view alone reached requeue-by-filter")
	}
	h.rec(t, viewer, req{method: http.MethodPost, target: "/ui/dispatch-jobs/djb_1/payload", datastar: true, form: url.Values{"payload": {"{}"}}})
	if len(h.ops.edits) != 0 {
		t.Error("view alone edited a payload")
	}

	// requeue allows requeueing (and, being a write, needs no view to do it) but not editing.
	requeuer := connUser(view, requeue)
	mustContain(t, h.do(t, requeuer, req{target: "/ui/dispatch-jobs"}), "Requeue selected", "Requeue all matching")
	d := h.do(t, requeuer, req{target: "/ui/dispatch-jobs/djb_1", datastar: true})
	mustContain(t, d, `action="/ui/dispatch-jobs/djb_1/requeue"`)
	mustNotContain(t, d, "Edit payload")
	h.do(t, requeuer, req{method: http.MethodPost, target: "/ui/dispatch-jobs/djb_1/requeue", datastar: true, form: url.Values{}})
	if len(h.ops.requeued) != 1 {
		t.Errorf("requeue permission did not requeue: %v", h.ops.requeued)
	}
	h.rec(t, requeuer, req{method: http.MethodPost, target: "/ui/dispatch-jobs/djb_1/payload", datastar: true, form: url.Values{"payload": {"{}"}}})
	if len(h.ops.edits) != 0 {
		t.Error("requeue permission edited a payload")
	}

	// edit-payload allows editing but not requeueing.
	editor := connUser(view, edit)
	d = h.do(t, editor, req{target: "/ui/dispatch-jobs/djb_1", datastar: true})
	mustContain(t, d, "Edit payload")
	mustNotContain(t, d, `action="/ui/dispatch-jobs/djb_1/requeue"`)
	h.do(t, editor, req{method: http.MethodPost, target: "/ui/dispatch-jobs/djb_1/payload", datastar: true, form: url.Values{"payload": {"{}"}}})
	if len(h.ops.edits) != 1 {
		t.Errorf("edit-payload permission did not edit: %v", h.ops.edits)
	}
	h.rec(t, editor, req{method: http.MethodPost, target: "/ui/dispatch-jobs/djb_1/requeue", datastar: true, form: url.Values{}})
	if len(h.ops.requeued) != 1 {
		t.Error("edit-payload permission requeued")
	}
}

// A job id in the search box finds that job whatever the window and the
// filters say (it is read on its own, with the detail page's access check);
// anything else stays a search by source.
func TestDispatchJobsSearchByID(t *testing.T) {
	h := newDJHarness()
	const id = "6GRSCM02H2KF8"
	// Far older than any window the list allows, and another tenant's.
	h.store.jobs = append(h.store.jobs, djJob(id, "orders:billing:invoice:created", common.DispatchCompleted, "clt_2", 60*24*60))

	for _, q := range []string{id, strings.ToLower(id), "  " + id + " "} {
		before := len(h.store.params)
		body := h.do(t, anchorAdmin(), req{target: "/ui/dispatch-jobs?statuses=FAILED&q=" + url.QueryEscape(q)})
		mustContain(t, body, `href="/ui/dispatch-jobs/`+id+`"`, "Showing the job with this ID", `data-testid="by-id-note"`, "Showing 1 dispatch job")
		mustNotContain(t, body, "djb_1", "default window", "No dates were chosen")
		if len(h.store.params) != before {
			t.Errorf("q=%q: the windowed list query ran as well", q)
		}
	}

	// The live search patches the same view.
	live := h.do(t, anchorAdmin(), req{target: "/ui/dispatch-jobs?q=" + id, datastar: true})
	mustContain(t, live, id, "Showing the job with this ID")

	// A caller who may not see the job gets no row for it: the text is then an
	// ordinary source search, which matches nothing.
	scoped := &auth.AuthContext{PrincipalID: "p", Scope: auth.ScopeClient, Clients: []string{"clt_1"}, Roles: []string{"r"}, Permissions: []string{djViewPerm}, PrincipalType: auth.PrincipalTypeUser}
	hidden := h.do(t, scoped, req{target: "/ui/dispatch-jobs?q=" + id})
	mustNotContain(t, hidden, `href="/ui/dispatch-jobs/`+id+`"`, "Showing the job with this ID")
	if p := h.store.params[len(h.store.params)-1]; p.Source == nil || *p.Source != id {
		t.Errorf("an id the caller cannot see was not searched as a source: %+v", p.Source)
	}

	// Not an id: a source search, windowed as before.
	h.do(t, anchorAdmin(), req{target: "/ui/dispatch-jobs?q=orders-service"})
	if p := h.store.params[len(h.store.params)-1]; p.Source == nil || *p.Source != "orders-service" || p.Since == nil {
		t.Errorf("source search params %+v", p)
	}
	for _, s := range []string{"", "djb_1", "6GRSCM02H2KF", "6GRSCM02H2KF8X", "6GRSCM02H2KF!"} {
		if looksLikeJobID(s) {
			t.Errorf("looksLikeJobID(%q) = true", s)
		}
	}
}

// Redrive is an action on a COMPLETED row, so its icon is an action's: a
// warning triangle on every completed job read as a problem with the job.
func TestDispatchJobRedriveIconIsNotAWarning(t *testing.T) {
	h := newDJHarness()
	body := h.do(t, anchorAdmin(), req{target: "/ui/dispatch-jobs"})
	i := strings.Index(body, "Redrive — deliver this COMPLETED job again")
	if i < 0 {
		t.Fatal("no redrive row action in the list")
	}
	end := i + strings.Index(body[i:], "</button>")
	if action := body[i:end]; !strings.Contains(action, "#i-send") || strings.Contains(action, "triangle-alert") {
		t.Errorf("redrive row action icon: %s", action)
	}
}

// filterOptions reads all retained values from msg_dispatch_job_values_seen
// (since = nil, matching /ui/events) rather than restricting to the last 7 days.
func TestDispatchJobsFilterOptionsPassesNilSince(t *testing.T) {
	h := newDJHarness()
	h.do(t, anchorAdmin(), req{target: "/ui/dispatch-jobs"})
	if len(h.store.sinces) == 0 {
		t.Fatal("expected DistinctValues to be called for filter options")
	}
	for i, since := range h.store.sinces {
		if since != nil {
			t.Errorf("DistinctValues call %d passed non-nil since = %v, want nil", i, *since)
		}
	}
}
