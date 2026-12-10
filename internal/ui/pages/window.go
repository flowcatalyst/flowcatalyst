package pages

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/timewindow"
	"github.com/flowcatalyst/framework/go/ui/kit"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// The created_at range control of the firehose lists (dispatch jobs, events):
// the presets, the custom from/to, the bounds they give a read and the bar
// that shows them. Both pages hold their reads to uiMaxWindowDays.

// uiMaxWindowDays is the widest range a list page reads at once. The firehose
// tables are large; a week is what an operator can usefully scan, and the range
// may sit anywhere in the retention. The API's own limits are not this one.
const uiMaxWindowDays = 7

// cappedWindowDays is the widest range a page may read: the configured maximum
// (non-positive: the dispatch-job default) or uiMaxWindowDays, whichever is
// smaller.
func cappedWindowDays(configured int) int {
	if configured < 1 {
		configured = dispatchjob.DefaultMaxWindowDays
	}
	return min(configured, uiMaxWindowDays)
}

type windowPreset struct {
	label string
	d     time.Duration
}

var (
	// windowPresets are the window picker's presets. The default (24 hours) is
	// the absence of a preset: the window then comes from the server and is
	// shown as defaulted.
	windowPresets = map[string]windowPreset{
		"1h": {"Last hour", time.Hour},
		"7d": {"Last week", 7 * 24 * time.Hour},
	}
	windowOrder = []string{"1h", "", "7d"}
)

const (
	// windowMinuteLayout is a custom bound with a time of day, in UTC (the
	// value of a datetime-local input).
	windowMinuteLayout = "2006-01-02T15:04"
)

// windowQuery is a list's time range in its URL: a preset key (empty is the
// default window) and a custom from/to, each a UTC day (YYYY-MM-DD) or a UTC
// minute (YYYY-MM-DDTHH:MM). Dates, when chosen, win over the preset.
type windowQuery struct {
	Window   string
	From, To string
}

func parseWindowQuery(v url.Values) windowQuery {
	w := windowQuery{From: validBound(v.Get("from")), To: validBound(v.Get("to"))}
	// Dates win over a preset, so a view with dates carries no preset.
	if _, ok := windowPresets[v.Get("window")]; ok && !w.custom() {
		w.Window = v.Get("window")
	}
	return w
}

// tooWide rewords the window rule's refusal for the page: the range the
// operator chose, in days, and what to do about it. Any other error is
// returned as it is.
func tooWide(err error, maxDays int) error {
	var uc *usecase.Error
	if !errors.As(err, &uc) || uc.Code != timewindow.TooLargeCode {
		return err
	}
	return usecase.Validation(timewindow.TooLargeCode,
		fmt.Sprintf("That range is too wide. At most %d days can be shown at once: choose a From and To no more than %d days apart.", maxDays, maxDays))
}

// parseBound reads a custom bound: a whole UTC day or a UTC minute. Anything
// else is no bound (a hand-edited URL still shows a list).
func parseBound(s string) (t time.Time, dayOnly, ok bool) {
	if t, err := time.Parse(time.DateOnly, s); err == nil {
		return t, true, true
	}
	if t, err := time.Parse(windowMinuteLayout, s); err == nil {
		return t, false, true
	}
	return time.Time{}, false, false
}

// validBound keeps a bound parseBound accepts; anything else is no bound.
func validBound(s string) string {
	if _, _, ok := parseBound(s); !ok {
		return ""
	}
	return s
}

// custom reports whether the range is chosen by dates.
func (w windowQuery) custom() bool { return w.From != "" || w.To != "" }

// customBounds is the chosen range as a read's bounds: a "from" day starts at
// the start of that day, a "to" day ends at the start of the next (the SPA's
// whole-day bounds, in UTC); a minute is that minute exactly.
func (w windowQuery) customBounds() (since, until *time.Time) {
	if t, _, ok := parseBound(w.From); ok {
		since = &t
	}
	if t, day, ok := parseBound(w.To); ok {
		if day {
			t = t.AddDate(0, 0, 1)
		}
		until = &t
	}
	return since, until
}

// bounds is the range a read starts from: the chosen dates, else the preset's
// since, else none (the server's default window then applies).
func (w windowQuery) bounds(now time.Time) (since, until *time.Time) {
	if since, until = w.customBounds(); since != nil || until != nil {
		return since, until
	}
	if p, ok := windowPresets[w.Window]; ok {
		s := now.Add(-p.d)
		return &s, nil
	}
	return nil, nil
}

// weekFrom closes a range that names only its start: a from further back than
// the page may read at once covers maxDays from it, not up to now, so an
// operator who looks back a month sees that week instead of a refusal. A from
// within maxDays of now keeps its open end.
func weekFrom(since, until *time.Time, now time.Time, maxDays int) *time.Time {
	if since == nil || until != nil {
		return until
	}
	span := time.Duration(maxDays) * 24 * time.Hour
	if now.Sub(*since) <= span {
		return nil
	}
	end := since.Add(span)
	return &end
}

// values are the URL parameters of the range.
func (w windowQuery) values() url.Values {
	v := url.Values{}
	if w.Window != "" {
		v.Set("window", w.Window)
	}
	if w.From != "" {
		v.Set("from", w.From)
	}
	if w.To != "" {
		v.Set("to", w.To)
	}
	return v
}

// hiddenFields keep the preset through a toolbar submit (the dates are inputs
// of the window bar, tied to the toolbar's form).
func (w windowQuery) hiddenFields() []kit.HiddenField {
	if w.Window == "" {
		return nil
	}
	return []kit.HiddenField{{Name: "window", Value: w.Window}}
}

// fromInput and toInput are the values of the datetime-local inputs: a day is
// shown as the instant it stands for (a "to" day ends at the start of the next).
func (w windowQuery) fromInput() string {
	since, _ := w.customBounds()
	if since == nil {
		return ""
	}
	return since.Format(windowMinuteLayout)
}

func (w windowQuery) toInput() string {
	_, until := w.customBounds()
	if until == nil {
		return ""
	}
	return until.Format(windowMinuteLayout)
}

// windowText is the line above the table: "Showing the last 24 hours" when
// the window ends about now, the dates otherwise (jobWindow.ts describeWindow).
func windowText(w timewindow.Window, now time.Time) string {
	span := w.To.Sub(w.From)
	if d := now.Sub(w.To); d < -5*time.Minute || d > 5*time.Minute {
		return "Showing " + w.From.UTC().Format("2006-01-02 15:04") + " to " + w.To.UTC().Format("2006-01-02 15:04") + " UTC"
	}
	switch hours := int(span.Round(time.Hour) / time.Hour); {
	case span < 90*time.Minute && span >= 30*time.Minute:
		return "Showing the last hour"
	case span < 90*time.Minute:
		return "Showing the last " + strconv.Itoa(max(1, int(span.Round(time.Minute)/time.Minute))) + " minutes"
	case hours >= 72 && hours%24 == 0:
		return "Showing the last " + strconv.Itoa(hours/24) + " days"
	default:
		return "Showing the last " + strconv.Itoa(hours) + " hours"
	}
}

// windowChoice is one preset button of the window bar.
type windowChoice struct {
	Label, Href string
	Active      bool
}

// windowChoices are the preset buttons; href is the page's URL for a preset.
func windowChoices(cur windowQuery, href func(key string) string) []windowChoice {
	out := make([]windowChoice, 0, len(windowOrder))
	for _, key := range windowOrder {
		label := "Last 24 hours"
		if p, ok := windowPresets[key]; ok {
			label = p.label
		}
		out = append(out, windowChoice{Label: label, Href: href(key), Active: !cur.custom() && cur.Window == key})
	}
	return out
}

// windowBarProps is the window bar of a list page: its preset buttons, the
// range the list applied and the custom range inputs.
type windowBarProps struct {
	// ID is the bar's element id; the inputs are {ID}-from and {ID}-to.
	ID string
	// FormID is the toolbar form the custom range inputs belong to, so they
	// submit with the list's other filters; Live is the Datastar action that
	// reads that form, and Nav the action of a preset link.
	FormID, Live, Nav string
	Choices           []windowChoice
	Text              string
	Defaulted         bool
	From, To          string
	// Note is the paragraph under the bar (empty: none); NoteTestID its
	// data-testid.
	Note, NoteTestID string
}

// listReadLimit is how long a list page waits for its table read. The lists
// are bounded by their time range, but a filter no index answers can still
// make a week of a busy table slow; past this the read is stopped and the
// operator is told how to narrow it, instead of a page that never arrives.
const listReadLimit = 10 * time.Second

// tooBroadCode is the refusal of a list read that ran out of time.
const tooBroadCode = "QUERY_TOO_BROAD"

// formatReadLimit renders limit for the operator refusal without ever saying
// "0 seconds" for sub-second limits.
func formatReadLimit(limit time.Duration) string {
	if limit < time.Second {
		return fmt.Sprintf("%d ms", max(1, int(limit/time.Millisecond)))
	}
	secs := int(limit.Round(time.Second) / time.Second)
	if secs == 1 {
		return "1 second"
	}
	return fmt.Sprintf("%d seconds", secs)
}

// boundedRead runs a list read for at most limit (non-positive: listReadLimit).
// A read stopped by that limit is a refusal in the operator's terms; a read
// stopped because the request itself ended, and any other failure, is returned
// as it is.
func boundedRead[T any](ctx context.Context, limit time.Duration, read func(context.Context) (T, error)) (T, error) {
	if limit <= 0 {
		limit = listReadLimit
	}
	bounded, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	out, err := read(bounded)
	if err != nil && ctx.Err() == nil && errors.Is(bounded.Err(), context.DeadlineExceeded) {
		return out, usecase.Validation(tooBroadCode, fmt.Sprintf(
			"This search took longer than %s and was stopped. Narrow the time range, choose a client or add a filter.",
			formatReadLimit(limit)))
	}
	return out, err
}

// readFailed is a list read's failure for the page: boundedRead's refusal as
// it is, anything else as the repository failure it is.
func readFailed(err error, what string) error {
	if _, ok := errors.AsType[*usecase.Error](err); ok {
		return err
	}
	return usecase.Internal("REPO", what, err)
}
