package pages

import (
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseWindowQuery(t *testing.T) {
	utc := func(y int, m time.Month, d, h, min int) time.Time { return time.Date(y, m, d, h, min, 0, 0, time.UTC) }
	t.Run("a day is a whole UTC day, to ends at the start of the next", func(t *testing.T) {
		w := parseWindowQuery(url.Values{"from": {"2026-10-01"}, "to": {"2026-10-02"}})
		since, until := w.customBounds()
		require.NotNil(t, since)
		require.NotNil(t, until)
		assert.True(t, since.Equal(utc(2026, 10, 1, 0, 0)))
		assert.True(t, until.Equal(utc(2026, 10, 3, 0, 0)))
	})
	t.Run("a minute is that minute exactly", func(t *testing.T) {
		w := parseWindowQuery(url.Values{"from": {"2026-10-01T08:15"}, "to": {"2026-10-01T09:45"}})
		since, until := w.customBounds()
		require.NotNil(t, since)
		require.NotNil(t, until)
		assert.True(t, since.Equal(utc(2026, 10, 1, 8, 15)))
		assert.True(t, until.Equal(utc(2026, 10, 1, 9, 45)))
		assert.Equal(t, "2026-10-01T08:15", w.fromInput())
		assert.Equal(t, "2026-10-01T09:45", w.toInput())
	})
	t.Run("a day and a minute may be mixed", func(t *testing.T) {
		w := parseWindowQuery(url.Values{"from": {"2026-10-01"}, "to": {"2026-10-01T09:45"}})
		since, until := w.customBounds()
		assert.True(t, since.Equal(utc(2026, 10, 1, 0, 0)))
		assert.True(t, until.Equal(utc(2026, 10, 1, 9, 45)))
	})
	t.Run("anything else is no bound", func(t *testing.T) {
		for _, bad := range []string{"yesterday", "2026-13-01", "2026-10-01T25:00", "2026-10-01 08:15", "2026-10-01T08:15:30", "2026-10-01T08:15Z", "1759739400"} {
			w := parseWindowQuery(url.Values{"from": {bad}, "to": {bad}})
			assert.Empty(t, w.From, bad)
			assert.Empty(t, w.To, bad)
			since, until := w.customBounds()
			assert.Nil(t, since, bad)
			assert.Nil(t, until, bad)
		}
	})
	t.Run("presets: 1h and 7d, the retired 3d and 31d and unknown keys are the default", func(t *testing.T) {
		assert.Equal(t, "1h", parseWindowQuery(url.Values{"window": {"1h"}}).Window)
		assert.Equal(t, "7d", parseWindowQuery(url.Values{"window": {"7d"}}).Window)
		for _, key := range []string{"3d", "31d", "5y", "24h"} {
			assert.Empty(t, parseWindowQuery(url.Values{"window": {key}}).Window, key)
			assert.Empty(t, parseDJQuery(url.Values{"window": {key}}).Window, key)
			assert.Empty(t, parseEvQuery(url.Values{"window": {key}}).Window, key)
		}
	})
	t.Run("dates win over a preset", func(t *testing.T) {
		now := utc(2026, 10, 19, 12, 0)
		since, _ := parseWindowQuery(url.Values{"window": {"7d"}, "from": {"2026-10-01"}}).bounds(now)
		assert.True(t, since.Equal(utc(2026, 10, 1, 0, 0)))
		since, until := parseWindowQuery(url.Values{"window": {"7d"}}).bounds(now)
		assert.True(t, since.Equal(now.Add(-7*24*time.Hour)))
		assert.Nil(t, until)
	})
}

// A configured maximum can only lower the page's week.
func TestCappedWindowDays(t *testing.T) {
	assert.Equal(t, 7, cappedWindowDays(0), "unset: the default 31, capped")
	assert.Equal(t, 7, cappedWindowDays(31))
	assert.Equal(t, 7, cappedWindowDays(7))
	assert.Equal(t, 3, cappedWindowDays(3))
}

func TestDispatchJobsPageCapsTheWindow(t *testing.T) {
	now := time.Date(2026, 10, 19, 12, 0, 0, 0, time.UTC)
	run := func(maxDays int, target string) (int, string, int) {
		h := newDJHarness()
		rec := serveMounted(t, anchorAdmin(), req{target: target},
			&DispatchJobs{Jobs: h.store, Ops: h.ops, Clients: newCliHarness().store, Shell: shellForTest(), MaxWindowDays: maxDays, Now: func() time.Time { return now }})
		return rec.Code, rec.Body.String(), len(h.store.params)
	}
	t.Run("a configured 31 does not widen the page: 10 days is refused", func(t *testing.T) {
		code, body, reads := run(31, "/ui/dispatch-jobs?from=2026-10-01&to=2026-10-10")
		assert.Equal(t, http.StatusBadRequest, code)
		assert.Contains(t, body, "At most 7 days can be shown at once")
		assert.Zero(t, reads, "no list read")
	})
	t.Run("exactly 7 days is read", func(t *testing.T) {
		code, _, reads := run(31, "/ui/dispatch-jobs?from=2026-10-01&to=2026-10-07")
		assert.Equal(t, http.StatusOK, code)
		assert.Equal(t, 1, reads)
	})
	t.Run("a configured 3 wins over the week: 5 days is refused", func(t *testing.T) {
		code, body, reads := run(3, "/ui/dispatch-jobs?from=2026-10-01&to=2026-10-05")
		assert.Equal(t, http.StatusBadRequest, code)
		assert.Contains(t, body, "At most 3 days can be shown at once")
		assert.Zero(t, reads)
	})
	t.Run("a configured 3 still allows 3 days", func(t *testing.T) {
		code, _, _ := run(3, "/ui/dispatch-jobs?from=2026-10-01&to=2026-10-03")
		assert.Equal(t, http.StatusOK, code)
	})
	t.Run("a custom minute range is the page's range and keeps its form", func(t *testing.T) {
		h := newDJHarness()
		rec := serveMounted(t, anchorAdmin(), req{target: "/ui/dispatch-jobs?from=2026-10-18T08:15&to=2026-10-18T09:45"},
			&DispatchJobs{Jobs: h.store, Ops: h.ops, Clients: newCliHarness().store, Shell: shellForTest(), Now: func() time.Time { return now }})
		body := rec.Body.String()
		require.Equal(t, http.StatusOK, rec.Code)
		mustContain(t, body, `value="2026-10-18T08:15"`, `value="2026-10-18T09:45"`, `form="dj-list"`, "Showing 2026-10-18 08:15 to 2026-10-18 09:45 UTC")
		p := h.store.params[len(h.store.params)-1]
		assert.True(t, p.Since.Equal(time.Date(2026, 10, 18, 8, 15, 0, 0, time.UTC)))
		assert.True(t, p.Until.Equal(time.Date(2026, 10, 18, 9, 45, 0, 0, time.UTC)))
	})
}

// A 7-day preset is cut from the clock once; read against a clock that has
// moved on, it would be a moment over the 7-day maximum and refused.
func TestSevenDayPresetOnTheRealClock(t *testing.T) {
	store := newEvStore()
	rec := serveMounted(t, anchorAdmin(), req{target: "/ui/events?window=7d"}, &Events{Events: store, Clients: newCliHarness().store, Shell: shellForTest()})
	assert.Equal(t, http.StatusOK, rec.Code)
	h := newDJHarness()
	rec = serveMounted(t, anchorAdmin(), req{target: "/ui/dispatch-jobs?window=7d"},
		&DispatchJobs{Jobs: h.store, Ops: h.ops, Clients: newCliHarness().store, Shell: shellForTest()})
	assert.Equal(t, http.StatusOK, rec.Code)
}

// A from with no to, further back than the page reads at once, is the week
// from it; one within the week keeps its open end, and a chosen to is kept.
func TestWeekFrom(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	old := now.AddDate(0, 0, -30)
	recent := now.AddDate(0, 0, -3)
	chosen := now.AddDate(0, 0, -29)

	if got := weekFrom(&old, nil, now, 7); got == nil || !got.Equal(old.AddDate(0, 0, 7)) {
		t.Errorf("a from 30 days back: until = %v, want the week from it", got)
	}
	if got := weekFrom(&old, nil, now, 3); got == nil || !got.Equal(old.AddDate(0, 0, 3)) {
		t.Errorf("a smaller maximum: until = %v, want 3 days from it", got)
	}
	if got := weekFrom(&recent, nil, now, 7); got != nil {
		t.Errorf("a from within the week: until = %v, want open", got)
	}
	if got := weekFrom(&old, &chosen, now, 7); got != &chosen {
		t.Errorf("a chosen to is kept, got %v", got)
	}
	if got := weekFrom(nil, nil, now, 7); got != nil {
		t.Errorf("no from: until = %v, want none", got)
	}
}
