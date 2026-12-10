package pages

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/a-h/templ"
	"github.com/go-chi/chi/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription"
	subops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/ui/shell"
	"github.com/flowcatalyst/framework/go/ui/ds"
	"github.com/flowcatalyst/framework/go/ui/kit"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// The replay section of the subscription detail: ask for the events the
// subscription has no dispatch job for to be raised again from a chosen time,
// watch the replay while it runs, cancel it, and read the recent history. The
// work is done by the background worker (internal/stream/replay.go); this
// file only requests, cancels and reports.

const (
	subReplayID           = "sub-replay"
	subReplayPreviewID    = "sub-replay-preview"
	subReplayCancelDialog = "sub-replay-cancel"
	// subReplayHistoryRows is how many past replays the section lists.
	subReplayHistoryRows = 5
)

// SubscriptionReplays is the slice of the replay repository the page reads.
type SubscriptionReplays interface {
	FindLive(ctx context.Context, subscriptionID string) (*subscription.Replay, error)
	Recent(ctx context.Context, subscriptionID string, limit int32) ([]subscription.Replay, error)
	FindByID(ctx context.Context, id ids.SubscriptionReplayID) (*subscription.Replay, error)
}

// ReplayCommands are the replay operations the page runs; ReplayOps runs the
// use cases.
type ReplayCommands interface {
	// Preview is what a replay from this time would cover (a read).
	Preview(ctx context.Context, subscriptionID string, from time.Time) (*subops.ReplayPreview, error)
	Request(ctx context.Context, subscriptionID string, from time.Time) error
	Cancel(ctx context.Context, replayID string) error
	// Limits are the bounds the preview and the request enforce.
	Limits() subops.ReplayLimits
}

// ReplayOps runs the replay use cases through the unit of work, exactly as
// the API would.
type ReplayOps struct {
	Subs    *subscription.Repository
	Replays *subscription.ReplayRepository
	Planner *subops.ReplayPlanner
	UoW     *usecasepgx.UnitOfWork
}

// Preview asks the planner.
func (o ReplayOps) Preview(ctx context.Context, subscriptionID string, from time.Time) (*subops.ReplayPreview, error) {
	return o.Planner.Preview(ctx, subscriptionID, from)
}

// Request runs RequestSubscriptionReplay.
func (o ReplayOps) Request(ctx context.Context, subscriptionID string, from time.Time) error {
	_, err := usecaseop.Run(ctx, o.UoW, subops.RequestSubscriptionReplay(o.Subs, o.Replays, o.Planner),
		subops.RequestReplayCommand{SubscriptionID: subscriptionID, From: from}, auth.NewExecutionContext(ctx))
	return err
}

// Cancel runs CancelSubscriptionReplay.
func (o ReplayOps) Cancel(ctx context.Context, replayID string) error {
	_, err := usecaseop.Run(ctx, o.UoW, subops.CancelSubscriptionReplay(o.Replays),
		subops.CancelReplayCommand{ReplayID: replayID}, auth.NewExecutionContext(ctx))
	return err
}

// Limits are the planner's.
func (o ReplayOps) Limits() subops.ReplayLimits { return o.Planner.Limits }

// ── view ───────────────────────────────────────────────────────────────

// replayRow is one replay, as the status panel and the history show it.
type replayRow struct {
	ID, Status, StatusLabel string
	StatusVariant           kit.BadgeVariant
	Requested, From, To     string
	EventsRead, JobsCreated string
	SkippedExisting         string
	SkippedExpired          string
	// Skipped is both skip counters together, for the history.
	Skipped string
	// Note is the error or reason, "" when there is none.
	Note string
}

// replayPreviewView is the preview, in the words the operator reads.
type replayPreviewView struct {
	Events     string
	Skipped    string
	EventTypes []string
	// TooMany: more events than one replay may cover; no Start button.
	TooMany bool
	Limit   string
	// CouldNotCount: the count did not finish in time; no Start button
	// (matches RequestSubscriptionReplay, which refuses TooManyToCount).
	CouldNotCount bool
}

func (p replayPreviewView) canStart() bool { return !p.TooMany && !p.CouldNotCount }

type subReplayView struct {
	SubID, Base string
	// CanReplay: the caller may pause and resume the subscription, which is
	// the permission that starts and cancels a replay.
	CanReplay bool
	// MakesJobs: the subscription is ACTIVE or PAUSED (not DISABLED); a
	// replay needs it so.
	MakesJobs bool
	Live      *replayRow
	History   []replayRow
	// Form shows the replay form; From is its value, Min and Max its bounds.
	Form        bool
	From        string
	Min, Max    string
	MaxDays     int
	Preview     *replayPreviewView
	Error       string
	Unavailable string
	refreshExpr string
}

func (v subReplayView) tick() string { return v.refreshExpr }

func (v subReplayView) startExpr() string {
	return "@post('" + v.Base + "/replay', {contentType: 'form', retryMaxCount: 0})"
}

func (v subReplayView) previewExpr() string {
	return "@get('" + v.Base + "/replay/preview', {contentType: 'form', retryMaxCount: 0})"
}

func (v subReplayView) openExpr() string {
	return "@get('" + v.Base + "/replay', {retryMaxCount: 0})"
}

func (v subReplayView) closeExpr() string {
	return "@get('" + v.Base + "/replay/status', {retryMaxCount: 0})"
}

func (v subReplayView) previewClear() string {
	return "document.getElementById('" + subReplayPreviewID + "').replaceChildren()"
}

func (v subReplayView) cancelAttrs() templ.Attributes {
	return confirmTrigger(subReplayCancelDialog, v.Base+"/replay/"+kit.ID(v.Live.ID)+"/cancel")
}

func replayStatusLabel(s subscription.ReplayStatus) (string, kit.BadgeVariant) {
	switch s {
	case subscription.ReplayPending:
		return "Waiting to start", kit.BadgeInfo
	case subscription.ReplayRunning:
		return "Running", kit.BadgeInfo
	case subscription.ReplayCompleted:
		return "Completed", kit.BadgeSuccess
	case subscription.ReplayCancelled:
		return "Cancelled", kit.BadgeSecondary
	case subscription.ReplayFailed:
		return "Failed", kit.BadgeDestructive
	}
	return string(s), kit.BadgeSecondary
}

func replayTime(t time.Time) string { return t.UTC().Format("2006-01-02 15:04") + " UTC" }

func toReplayRow(r subscription.Replay) replayRow {
	label, variant := replayStatusLabel(r.Status)
	row := replayRow{
		ID: string(r.ID), Status: string(r.Status), StatusLabel: label, StatusVariant: variant,
		Requested: replayTime(r.CreatedAt), From: replayTime(r.FromAt), To: replayTime(r.ToAt),
		EventsRead: pushNumber(int(r.EventsRead)), JobsCreated: pushNumber(int(r.JobsCreated)),
		SkippedExisting: pushNumber(int(r.SkippedExisting)),
	}
	skipped := r.SkippedExisting
	// -1 is "not counted": the count at the start timed out.
	if r.SkippedExpired < 0 {
		row.SkippedExpired = "Not counted"
	} else {
		row.SkippedExpired = pushNumber(int(r.SkippedExpired))
		skipped += r.SkippedExpired
	}
	row.Skipped = pushNumber(int(skipped))
	if r.LastError != nil {
		row.Note = *r.LastError
	}
	return row
}

func (h *Subscriptions) replaysOn() bool { return h.Replays != nil && h.ReplayOps != nil }

func (h *Subscriptions) now() time.Time {
	if h.Now != nil {
		return h.Now().UTC()
	}
	return time.Now().UTC()
}

// replayOpts are what a response adds to the section: the open form, its
// value, a preview and a refusal to show.
type replayOpts struct {
	Form    bool
	From    string
	Preview *replayPreviewView
	Error   string
}

// replayView builds the section for one subscription, nil when replays are
// not wired.
func (h *Subscriptions) replayView(ctx context.Context, ac *auth.AuthContext, s *subscription.Subscription, o replayOpts) *subReplayView {
	if !h.replaysOn() {
		return nil
	}
	limits := h.ReplayOps.Limits()
	now := h.now()
	v := &subReplayView{
		SubID: s.ID, Base: subURL(s.ID),
		CanReplay: auth.CanUpdateSubscriptions(ac) == nil,
		MakesJobs: s.Status.MakesJobs(),
		MaxDays:   limits.MaxDays,
		// Rounded up to the minute so the first choosable minute is allowed.
		Min:  now.AddDate(0, 0, -limits.MaxDays).Truncate(time.Minute).Add(time.Minute).Format(windowMinuteLayout),
		Max:  now.Truncate(time.Minute).Format(windowMinuteLayout),
		From: o.From, Preview: o.Preview, Error: o.Error,
	}
	v.refreshExpr = "$" + kit.Signal(subDrawerSig) + " === '" + kit.ID(s.ID) + "' && @get('" + v.Base + "/replay/status', {retryMaxCount: 0})"
	live, err := h.Replays.FindLive(ctx, s.ID)
	if err != nil {
		slog.ErrorContext(ctx, "ui: subscription replay not read", "id", s.ID, "err", err)
		v.Unavailable = "The replays of this subscription could not be read."
		return v
	}
	recent, err := h.Replays.Recent(ctx, s.ID, subReplayHistoryRows)
	if err != nil {
		slog.ErrorContext(ctx, "ui: subscription replays not read", "id", s.ID, "err", err)
		v.Unavailable = "The replays of this subscription could not be read."
		return v
	}
	if live != nil {
		row := toReplayRow(*live)
		v.Live = &row
	}
	for _, r := range recent {
		v.History = append(v.History, toReplayRow(r))
	}
	v.Form = o.Form && v.CanReplay && v.MakesJobs && v.Live == nil
	return v
}

// ── handlers ───────────────────────────────────────────────────────────

func (h *Subscriptions) mountReplay(r chi.Router, post chi.Router) {
	if !h.replaysOn() {
		return
	}
	r.Get("/subscriptions/{id}/replay", h.replayForm)
	r.Get("/subscriptions/{id}/replay/preview", h.replayPreview)
	r.Get("/subscriptions/{id}/replay/status", h.replayStatus)
	post.Post("/subscriptions/{id}/replay", h.replayStart)
	post.Post("/subscriptions/{id}/replay/{replayId}/cancel", h.replayCancel)
}

// replayTarget runs the checks every replay route shares: the permission the
// route needs, a valid id, and the subscription's read with its client check.
func (h *Subscriptions) replayTarget(w http.ResponseWriter, r *http.Request, check func(*auth.AuthContext) error) (*auth.AuthContext, *subscription.Subscription, bool) {
	ctx := r.Context()
	ac := auth.FromContext(ctx)
	if err := check(ac); err != nil {
		h.Shell.Fail(w, r, err)
		return nil, nil, false
	}
	id, err := subID(r)
	if err != nil {
		h.Shell.Fail(w, r, err)
		return nil, nil, false
	}
	s, err := h.loadSubscription(ctx, ac, id)
	if err != nil {
		h.Shell.Fail(w, r, err)
		return nil, nil, false
	}
	return ac, s, true
}

// toDetail sends a request that is not a Datastar one (a link opened by hand)
// to the subscription's page.
func (h *Subscriptions) toDetail(w http.ResponseWriter, r *http.Request, id string) bool {
	if ds.IsDatastar(r) {
		return false
	}
	http.Redirect(w, r, subURL(id), http.StatusSeeOther)
	return true
}

func (h *Subscriptions) patchReplay(sse *ds.SSE, r *http.Request, v *subReplayView) {
	if v == nil {
		return
	}
	if err := sse.Patch(subReplayBody(*v)); err != nil {
		slog.DebugContext(r.Context(), "ui: replay patch not delivered", "err", err)
	}
}

// replayForm opens the form (GET /subscriptions/{id}/replay).
func (h *Subscriptions) replayForm(w http.ResponseWriter, r *http.Request) {
	ac, s, ok := h.replayTarget(w, r, auth.CanUpdateSubscriptions)
	if !ok || h.toDetail(w, r, s.ID) {
		return
	}
	h.patchReplay(ds.NewSSE(w, r), r, h.replayView(r.Context(), ac, s, replayOpts{Form: true, From: r.URL.Query().Get("from")}))
}

// replayStatus is the section as it is now: the live panel's refresh, and
// what the form's Close shows.
func (h *Subscriptions) replayStatus(w http.ResponseWriter, r *http.Request) {
	ac, s, ok := h.replayTarget(w, r, auth.CanReadSubscriptions)
	if !ok || h.toDetail(w, r, s.ID) {
		return
	}
	h.patchReplay(ds.NewSSE(w, r), r, h.replayView(r.Context(), ac, s, replayOpts{}))
}

// parseReplayFrom reads the From input: a UTC minute, as a datetime-local
// input sends it.
func parseReplayFrom(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, usecase.Validation("FROM_REQUIRED", "Choose the time to replay from.")
	}
	for _, layout := range []string{windowMinuteLayout, "2006-01-02T15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, usecase.Validation("FROM_INVALID", "Enter the start as a UTC date and time.")
}

// refusal is the message of an error the operator can act on (a 400, 409 or
// 422 of the use case), to show in the form; anything else is not a refusal
// the form shows.
func refusal(r *http.Request, err error) (string, bool) {
	status, message := shell.Classify(r, err)
	switch status {
	case http.StatusBadRequest, http.StatusConflict, http.StatusUnprocessableEntity:
		return message, true
	}
	return "", false
}

func (h *Subscriptions) previewView(p *subops.ReplayPreview) *replayPreviewView {
	limits := h.ReplayOps.Limits()
	out := &replayPreviewView{EventTypes: p.EventTypes, Limit: pushNumber(int(limits.MaxEvents))}
	switch {
	case p.TooManyToCount:
		out.CouldNotCount = true
	case p.OverLimit:
		out.TooMany = true
	default:
		expired := min(max(p.Expired, 0), p.Candidates)
		out.Events = pushNumber(int(p.Candidates - expired))
		out.Skipped = pushNumber(int(expired))
	}
	return out
}

// replayPreview checks a start (GET /subscriptions/{id}/replay/preview): the
// preview, or the refusal, patched under the form.
func (h *Subscriptions) replayPreview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ac, s, ok := h.replayTarget(w, r, auth.CanUpdateSubscriptions)
	if !ok || h.toDetail(w, r, s.ID) {
		return
	}
	v := h.replayView(ctx, ac, s, replayOpts{Form: true, From: r.URL.Query().Get("from")})
	sse := ds.NewSSE(w, r)
	if !v.Form {
		h.patchReplay(sse, r, v)
		return
	}
	from, err := parseReplayFrom(r.URL.Query().Get("from"))
	if err == nil {
		var p *subops.ReplayPreview
		if p, err = h.ReplayOps.Preview(ctx, s.ID, from); err == nil {
			v.Preview = h.previewView(p)
		}
	}
	if err != nil {
		msg, ok := refusal(r, err)
		if !ok {
			h.Shell.FailSSE(sse, r, err)
			return
		}
		v.Error = msg
	}
	if e := sse.Patch(subReplayPreview(*v), ds.Inner("#"+subReplayPreviewID)); e != nil {
		slog.DebugContext(ctx, "ui: replay preview not delivered", "err", e)
	}
}

// replayStart requests the replay (POST /subscriptions/{id}/replay).
func (h *Subscriptions) replayStart(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ac, s, ok := h.replayTarget(w, r, auth.CanUpdateSubscriptions)
	if !ok {
		return
	}
	raw := r.PostFormValue("from")
	from, err := parseReplayFrom(raw)
	if err == nil {
		err = h.ReplayOps.Request(ctx, s.ID, from)
	}
	if !ds.IsDatastar(r) {
		if err != nil {
			h.Shell.Fail(w, r, err)
			return
		}
		h.Shell.SetFlash(w, flashReplayRequested)
		http.Redirect(w, r, subURL(s.ID), http.StatusSeeOther)
		return
	}
	sse := ds.NewSSE(w, r)
	if err != nil {
		msg, ok := refusal(r, err)
		if !ok {
			h.Shell.FailSSE(sse, r, err)
			return
		}
		h.patchReplay(sse, r, h.replayView(ctx, ac, s, replayOpts{Form: true, From: raw, Error: msg}))
		return
	}
	h.patchReplay(sse, r, h.replayView(ctx, ac, s, replayOpts{}))
	if err := flashKey(sse, flashReplayRequested); err != nil {
		slog.DebugContext(ctx, "ui: replay flash not delivered", "err", err)
	}
}

// replayCancel cancels a live replay (POST /subscriptions/{id}/replay/{replayId}/cancel).
func (h *Subscriptions) replayCancel(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ac, s, ok := h.replayTarget(w, r, auth.CanUpdateSubscriptions)
	if !ok {
		return
	}
	rid := chi.URLParam(r, "replayId")
	replayID, err := ids.ParseSubscriptionReplayID(rid)
	if err != nil || !kit.ValidID(rid) {
		h.Shell.Fail(w, r, httperror.NotFound("SubscriptionReplay", rid))
		return
	}
	rep, err := h.Replays.FindByID(ctx, replayID)
	switch {
	case err != nil:
		h.Shell.Fail(w, r, usecase.Internal("REPO", "find_by_id failed", err))
		return
	case rep == nil || rep.SubscriptionID != s.ID:
		// A replay of another subscription is not found here.
		h.Shell.Fail(w, r, httperror.NotFound("SubscriptionReplay", rid))
		return
	}
	err = h.ReplayOps.Cancel(ctx, rid)
	if !ds.IsDatastar(r) {
		if err != nil {
			h.Shell.Fail(w, r, err)
			return
		}
		h.Shell.SetFlash(w, flashReplayCancelled)
		http.Redirect(w, r, subURL(s.ID), http.StatusSeeOther)
		return
	}
	sse := ds.NewSSE(w, r)
	h.patchReplay(sse, r, h.replayView(ctx, ac, s, replayOpts{}))
	if err != nil {
		h.Shell.FailSSE(sse, r, err)
		return
	}
	if err := flashKey(sse, flashReplayCancelled); err != nil {
		slog.DebugContext(ctx, "ui: replay flash not delivered", "err", err)
	}
}
