package pages

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription"
	subops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription/operations"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// replayNow is the page's clock in these tests.
var replayNow = time.Date(2026, 12, 9, 12, 0, 30, 0, time.UTC)

type fakeReplays struct{ rows []subscription.Replay }

func (f *fakeReplays) FindLive(_ context.Context, subID string) (*subscription.Replay, error) {
	for i := range f.rows {
		if f.rows[i].SubscriptionID == subID && f.rows[i].Status.Live() {
			r := f.rows[i]
			return &r, nil
		}
	}
	return nil, nil
}

func (f *fakeReplays) Recent(_ context.Context, subID string, limit int32) ([]subscription.Replay, error) {
	var out []subscription.Replay
	for i := len(f.rows) - 1; i >= 0 && len(out) < int(limit); i-- {
		if f.rows[i].SubscriptionID == subID {
			out = append(out, f.rows[i])
		}
	}
	return out, nil
}

func (f *fakeReplays) FindByID(_ context.Context, id ids.SubscriptionReplayID) (*subscription.Replay, error) {
	for i := range f.rows {
		if f.rows[i].ID == id {
			r := f.rows[i]
			return &r, nil
		}
	}
	return nil, nil
}

// fakeReplayOps stands for the use cases: it keeps the rule that one replay
// may be live per subscription, and records what was asked.
type fakeReplayOps struct {
	store     *fakeReplays
	preview   *subops.ReplayPreview
	err       error
	requested []time.Time
	previewed []time.Time
	cancelled []string
}

func (o *fakeReplayOps) Preview(_ context.Context, _ string, from time.Time) (*subops.ReplayPreview, error) {
	o.previewed = append(o.previewed, from)
	if o.err != nil {
		return nil, o.err
	}
	return o.preview, nil
}

func (o *fakeReplayOps) Request(ctx context.Context, subID string, from time.Time) error {
	if o.err != nil {
		return o.err
	}
	if live, _ := o.store.FindLive(ctx, subID); live != nil {
		return usecase.Validation(subscription.ReplayAlreadyLive, "the subscription already has a replay pending or running")
	}
	o.requested = append(o.requested, from)
	o.store.rows = append(o.store.rows, subscription.Replay{
		ID: ids.NewSubscriptionReplayID(), SubscriptionID: subID, FromAt: from, ToAt: replayNow, CreatedAt: replayNow,
		Status: subscription.ReplayPending,
	})
	return nil
}

func (o *fakeReplayOps) Cancel(_ context.Context, replayID string) error {
	for i := range o.store.rows {
		if string(o.store.rows[i].ID) == replayID {
			if !o.store.rows[i].Status.Live() {
				return usecase.Validation(subscription.ReplayNotLive, "the replay has already finished")
			}
			o.store.rows[i].Status = subscription.ReplayCancelled
			o.cancelled = append(o.cancelled, replayID)
			return nil
		}
	}
	return nil
}

func (o *fakeReplayOps) Limits() subops.ReplayLimits {
	return subops.ReplayLimits{MaxDays: 7, MaxEvents: 1_000_000}
}

type replayHarness struct {
	*subHarness
	replays *fakeReplays
	rops    *fakeReplayOps
}

func newReplayHarness() *replayHarness {
	h := &replayHarness{subHarness: newSubHarness(), replays: &fakeReplays{}}
	h.rops = &fakeReplayOps{store: h.replays, preview: &subops.ReplayPreview{
		EventTypes: []string{"orders:sales:order:placed", "orders:sales:order:shipped"}, Candidates: 1300, Expired: 96,
	}}
	return h
}

func (h *replayHarness) rec(t *testing.T, ac *auth.AuthContext, q req) *httptest.ResponseRecorder {
	t.Helper()
	page := &Subscriptions{
		Subs: h.subs, Ops: h.ops, Pools: fixturePools(), Connections: newConnHarness().conns, ServiceAccounts: fakeSAs{},
		EventTypes: h.ets, Apps: fakeApps{}, Clients: someClients(), Replays: h.replays, ReplayOps: h.rops,
		Now: func() time.Time { return replayNow }, Shell: shellForTest(),
	}
	return serveMounted(t, ac, q, page)
}

func (h *replayHarness) do(t *testing.T, ac *auth.AuthContext, q req) string {
	t.Helper()
	return h.rec(t, ac, q).Body.String()
}

func (h *replayHarness) seed(subID string, status subscription.ReplayStatus) subscription.Replay {
	r := subscription.Replay{
		ID: ids.NewSubscriptionReplayID(), SubscriptionID: subID, FromAt: replayNow.Add(-48 * time.Hour), ToAt: replayNow.Add(-time.Hour),
		CreatedAt: replayNow.Add(-time.Hour), Status: status, EventsRead: 1500, JobsCreated: 1200, SkippedExisting: 300, SkippedExpired: -1,
	}
	h.replays.rows = append(h.replays.rows, r)
	return r
}

const (
	subUpdatePerm  = "platform:messaging:subscription:update"
	replayFromOK   = "2026-12-08T09:30"
	replayRefusal  = "the replay may start at most the maximum number of days back"
	replayStartBtn = "Start replay"
)

// 1. The section shows to a caller who may pause and resume; a view-only
// caller sees the history and no button, and cannot start or cancel.
func TestReplaySectionPermissions(t *testing.T) {
	h := newReplayHarness()
	live := h.seed("sub_1", subscription.ReplayRunning)

	admin := h.do(t, anchorAdmin(), req{target: "/ui/subscriptions/sub_1", datastar: true})
	mustContain(t, admin, `id="sub-replay"`, "Replay events", "Recent replays")
	h.replays.rows = nil
	admin = h.do(t, anchorAdmin(), req{target: "/ui/subscriptions/sub_1", datastar: true})
	mustContain(t, admin, `data-on:click="@get(&#39;/ui/subscriptions/sub_1/replay&#39;, {retryMaxCount: 0})"`, "Replay events")

	h.replays.rows = []subscription.Replay{live}
	viewer := h.do(t, connUser(subViewPerm), req{target: "/ui/subscriptions/sub_1", datastar: true})
	mustContain(t, viewer, `id="sub-replay"`, "Recent replays", "Running")
	mustNotContain(t, viewer, "Cancel replay", "/cancel", "data-on:click=\"@get(&#39;/ui/subscriptions/sub_1/replay&#39;")
	h.replays.rows = nil
	viewer = h.do(t, connUser(subViewPerm), req{target: "/ui/subscriptions/sub_1", datastar: true})
	mustNotContain(t, viewer, ">Replay events<\n", "@get(&#39;/ui/subscriptions/sub_1/replay&#39;")

	// A view-only caller is refused every replay route, and nothing is made.
	v := connUser(subViewPerm)
	for _, q := range []req{
		{target: "/ui/subscriptions/sub_1/replay"},
		{target: "/ui/subscriptions/sub_1/replay/preview?from=" + replayFromOK},
		{method: http.MethodPost, target: "/ui/subscriptions/sub_1/replay", form: url.Values{"from": {replayFromOK}}},
		{method: http.MethodPost, target: "/ui/subscriptions/sub_1/replay/" + string(live.ID) + "/cancel", form: url.Values{}},
	} {
		if rec := h.rec(t, v, q); rec.Code != http.StatusForbidden {
			t.Errorf("%s %s by a viewer: %d", q.method, q.target, rec.Code)
		}
	}
	h.rec(t, v, req{method: http.MethodPost, target: "/ui/subscriptions/sub_1/replay", datastar: true, form: url.Values{"from": {replayFromOK}}})
	if len(h.rops.requested) != 0 || len(h.rops.cancelled) != 0 || len(h.replays.rows) != 0 {
		t.Fatalf("a viewer made a replay: %v %v %d", h.rops.requested, h.rops.cancelled, len(h.replays.rows))
	}

	// The permission is the one that pauses and resumes.
	u := connUser(subViewPerm, subUpdatePerm)
	mustContain(t, h.do(t, u, req{target: "/ui/subscriptions/sub_1/replay", datastar: true}), "From (UTC)")
}

// 2. A DISABLED subscription shows the button disabled with the reason, and a
// start is refused with the operation's message. A PAUSED one replays (its
// jobs are held with the rest).
func TestReplayNotActive(t *testing.T) {
	h := newReplayHarness()
	// sub_2 is PAUSED: the form opens.
	mustContain(t, h.do(t, anchorAdmin(), req{target: "/ui/subscriptions/sub_2/replay", datastar: true}), "From (UTC)")

	h.subs.subs[1].Status = subscription.StatusDisabled
	body := h.do(t, anchorAdmin(), req{target: "/ui/subscriptions/sub_2", datastar: true})
	mustContain(t, body, `aria-disabled="true"`, " disabled", "Enable the subscription to replay its events")
	mustNotContain(t, body, "@get(&#39;/ui/subscriptions/sub_2/replay&#39;")
	// The form does not open for it either.
	mustNotContain(t, h.do(t, anchorAdmin(), req{target: "/ui/subscriptions/sub_2/replay", datastar: true}), "From (UTC)")

	h.rops.err = usecase.Validation(subops.ReplayNotActive, "the subscription is disabled; enable it first")
	out := h.do(t, anchorAdmin(), req{method: http.MethodPost, target: "/ui/subscriptions/sub_2/replay", datastar: true, form: url.Values{"from": {replayFromOK}}})
	mustContain(t, out, "the subscription is disabled; enable it first")
	if len(h.replays.rows) != 0 {
		t.Fatal("a replay was created")
	}
}

// 3. The preview in plain words; too many and could not count both hide Start.
func TestReplayPreview(t *testing.T) {
	h := newReplayHarness()
	get := func() string {
		return h.do(t, anchorAdmin(), req{target: "/ui/subscriptions/sub_1/replay/preview?from=" + replayFromOK, datastar: true})
	}
	body := get()
	mustContain(t, body, "1,204 events", "96 more are skipped because they are older than the subscription's max age",
		"orders:sales:order:placed", "orders:sales:order:shipped",
		"Events that already have a dispatch job are skipped. Use requeue on the dispatch job to deliver one again.",
		"Deliveries for this subscription are held until the replay finishes, so older events arrive before newer ones.", replayStartBtn)
	if got := h.rops.previewed; len(got) != 1 || !got[0].Equal(time.Date(2026, 12, 8, 9, 30, 0, 0, time.UTC)) {
		t.Errorf("previewed from %v", got)
	}

	h.rops.preview = &subops.ReplayPreview{Candidates: 1_000_001, OverLimit: true, EventTypes: []string{"orders:sales:order:placed"}}
	body = get()
	mustContain(t, body, "more than 1,000,000 events")
	mustNotContain(t, body, replayStartBtn)

	h.rops.preview = &subops.ReplayPreview{TooManyToCount: true, EventTypes: []string{"orders:sales:order:placed"}}
	body = get()
	mustContain(t, body, "could not be counted in time", "Choose a later start")
	mustNotContain(t, body, "1,204", replayStartBtn)
}

// 4. Start creates one replay; the panel shows it waiting and the hold.
func TestReplayStart(t *testing.T) {
	h := newReplayHarness()
	form := h.do(t, anchorAdmin(), req{target: "/ui/subscriptions/sub_1/replay", datastar: true})
	mustContain(t, form, `type="datetime-local"`, `name="from"`, "From (UTC)",
		`min="2026-12-02T12:01"`, `max="2026-12-09T12:00"`,
		"Replays the events this subscription has no dispatch job for, from this time until now. At most 7 days back.")

	body := h.do(t, anchorAdmin(), req{method: http.MethodPost, target: "/ui/subscriptions/sub_1/replay", datastar: true, multipart: true, form: url.Values{"from": {replayFromOK}}})
	if len(h.rops.requested) != 1 || !h.rops.requested[0].Equal(time.Date(2026, 12, 8, 9, 30, 0, 0, time.UTC)) {
		t.Fatalf("requested %v: %s", h.rops.requested, body)
	}
	mustContain(t, body, "Waiting to start", "Deliveries held", "Replay requested", "data-on-interval__duration.3s", "Cancel replay",
		"Events read", "Jobs created", "Skipped: already had a job", "Skipped: past max age")
	mustNotContain(t, body, "From (UTC)")
}

// 5. A second start while one is live shows the refusal, and makes nothing.
func TestReplaySecondStart(t *testing.T) {
	h := newReplayHarness()
	h.seed("sub_1", subscription.ReplayRunning)
	body := h.do(t, anchorAdmin(), req{method: http.MethodPost, target: "/ui/subscriptions/sub_1/replay", datastar: true, form: url.Values{"from": {replayFromOK}}})
	mustContain(t, body, "the subscription already has a replay pending or running")
	if len(h.rops.requested) != 0 || len(h.replays.rows) != 1 {
		t.Fatalf("a second replay was made: %d rows", len(h.replays.rows))
	}
}

// 6. Cancel: the replay is cancelled, the panel offers the button again, the
// history lists it.
func TestReplayCancel(t *testing.T) {
	h := newReplayHarness()
	live := h.seed("sub_1", subscription.ReplayPending)
	other := h.seed("sub_3", subscription.ReplayPending)

	// A replay of another subscription is not found under this one.
	h.do(t, anchorAdmin(), req{method: http.MethodPost, target: "/ui/subscriptions/sub_1/replay/" + string(other.ID) + "/cancel", datastar: true, form: url.Values{}})
	if len(h.rops.cancelled) != 0 {
		t.Fatal("cancelled another subscription's replay")
	}
	mustContain(t, h.do(t, anchorAdmin(), req{target: "/ui/subscriptions/sub_1", datastar: true}),
		`/ui/subscriptions/sub_1/replay/`+string(live.ID)+`/cancel`)

	body := h.do(t, anchorAdmin(), req{method: http.MethodPost, target: "/ui/subscriptions/sub_1/replay/" + string(live.ID) + "/cancel", datastar: true, form: url.Values{}})
	if len(h.rops.cancelled) != 1 || h.rops.cancelled[0] != string(live.ID) || h.replays.rows[0].Status != subscription.ReplayCancelled {
		t.Fatalf("cancelled %v", h.rops.cancelled)
	}
	mustContain(t, body, "Replay events", "Cancelled", "Replay cancelled", `data-testid="replay-history"`)
	mustNotContain(t, body, "data-on-interval", "Deliveries held", "Cancel replay")

	// A replay that has finished cannot be cancelled again: the refusal shows.
	again := h.do(t, anchorAdmin(), req{method: http.MethodPost, target: "/ui/subscriptions/sub_1/replay/" + string(live.ID) + "/cancel", datastar: true, form: url.Values{}})
	mustContain(t, again, "the replay has already finished")
}

// 7. A client-scoped caller reaches no replay of another client's subscription.
func TestReplayClientScope(t *testing.T) {
	h := newReplayHarness()
	live := h.seed("sub_3", subscription.ReplayRunning) // sub_3 belongs to globex
	scoped := &auth.AuthContext{PrincipalID: "p", Scope: auth.ScopeClient, Clients: []string{"clt_acme"}, Roles: []string{"r"}, Permissions: []string{subViewPerm, subUpdatePerm}, PrincipalType: auth.PrincipalTypeUser}
	for _, q := range []req{
		{target: "/ui/subscriptions/sub_3/replay"},
		{target: "/ui/subscriptions/sub_3/replay/preview?from=" + replayFromOK},
		{target: "/ui/subscriptions/sub_3/replay/status"},
		{method: http.MethodPost, target: "/ui/subscriptions/sub_3/replay", form: url.Values{"from": {replayFromOK}}},
		{method: http.MethodPost, target: "/ui/subscriptions/sub_3/replay/" + string(live.ID) + "/cancel", form: url.Values{}},
	} {
		if rec := h.rec(t, scoped, q); rec.Code != http.StatusForbidden {
			t.Errorf("%s %s: %d", q.method, q.target, rec.Code)
		}
		q.datastar = true
		mustNotContain(t, h.do(t, scoped, q), "Waiting to start", "Running", "From (UTC)")
	}
	if len(h.rops.requested)+len(h.rops.cancelled)+len(h.rops.previewed) != 0 || h.replays.rows[0].Status != subscription.ReplayRunning {
		t.Fatalf("the scoped caller reached the operations: %v %v %v", h.rops.requested, h.rops.cancelled, h.rops.previewed)
	}
	// Its own client's subscription works.
	h.subs.subs[1].Status = subscription.StatusActive
	mustContain(t, h.do(t, scoped, req{target: "/ui/subscriptions/sub_2/replay", datastar: true}), "From (UTC)")
}

// 8. The status fragment carries a refresh while the replay is live and none
// once it has finished.
func TestReplayStatusRefresh(t *testing.T) {
	h := newReplayHarness()
	for _, st := range []subscription.ReplayStatus{subscription.ReplayPending, subscription.ReplayRunning} {
		h.replays.rows = nil
		h.seed("sub_1", st)
		body := h.do(t, anchorAdmin(), req{target: "/ui/subscriptions/sub_1/replay/status", datastar: true})
		mustContain(t, body, `data-on-interval__duration.3s=`, "/ui/subscriptions/sub_1/replay/status", "Deliveries held", "Cancel replay")
	}
	h.replays.rows[0].Status = subscription.ReplayRunning
	mustContain(t, h.do(t, anchorAdmin(), req{target: "/ui/subscriptions/sub_1/replay/status", datastar: true}), "Running")

	for _, st := range []subscription.ReplayStatus{subscription.ReplayCompleted, subscription.ReplayCancelled, subscription.ReplayFailed} {
		h.replays.rows = nil
		r := h.seed("sub_1", st)
		msg := "the worker gave up"
		h.replays.rows[0].LastError = &msg
		_ = r
		body := h.do(t, anchorAdmin(), req{target: "/ui/subscriptions/sub_1/replay/status", datastar: true})
		mustNotContain(t, body, "data-on-interval", "Deliveries held", "Cancel replay")
		mustContain(t, body, "the worker gave up", "Replay events")
	}
	// Past-age skips that were not counted are said so, in the live panel.
	h.replays.rows = nil
	h.seed("sub_1", subscription.ReplayRunning)
	mustContain(t, h.do(t, anchorAdmin(), req{target: "/ui/subscriptions/sub_1/replay/status", datastar: true}), "Not counted")
}

// 9. A start outside the allowed range, or none, is refused with the message.
func TestReplayFromOutOfRange(t *testing.T) {
	h := newReplayHarness()
	h.rops.err = usecase.Validation(subops.ReplayFromTooOld, replayRefusal)
	mustContain(t, h.do(t, anchorAdmin(), req{target: "/ui/subscriptions/sub_1/replay/preview?from=2026-11-01T00:00", datastar: true}), replayRefusal)
	body := h.do(t, anchorAdmin(), req{method: http.MethodPost, target: "/ui/subscriptions/sub_1/replay", datastar: true, form: url.Values{"from": {"2026-11-01T00:00"}}})
	mustContain(t, body, replayRefusal, `value="2026-11-01T00:00"`)
	if len(h.replays.rows) != 0 {
		t.Fatal("a replay was created")
	}
	h.rops.err = nil
	before := len(h.rops.previewed)
	mustContain(t, h.do(t, anchorAdmin(), req{target: "/ui/subscriptions/sub_1/replay/preview?from=", datastar: true}), "Choose the time to replay from.")
	mustContain(t, h.do(t, anchorAdmin(), req{target: "/ui/subscriptions/sub_1/replay/preview?from=yesterday", datastar: true}), "Enter the start as a UTC date and time.")
	if len(h.rops.previewed) != before {
		t.Fatal("a start that is not a time was previewed")
	}
}

func TestReplayHistoryLimit(t *testing.T) {
	h := newReplayHarness()
	for range 7 {
		h.seed("sub_1", subscription.ReplayCompleted)
	}
	body := h.do(t, anchorAdmin(), req{target: "/ui/subscriptions/sub_1/replay/status", datastar: true})
	if n := strings.Count(body, "Completed"); n != 5 {
		t.Errorf("history rows = %d, want 5", n)
	}
}

func TestReplayPreviewView_CanStartFailsClosed(t *testing.T) {
	if !(replayPreviewView{}).canStart() {
		t.Error("normal preview should allow start")
	}
	if (replayPreviewView{TooMany: true}).canStart() {
		t.Error("TooMany preview must not allow start")
	}
	if (replayPreviewView{CouldNotCount: true}).canStart() {
		t.Error("CouldNotCount preview must not allow start")
	}
}
