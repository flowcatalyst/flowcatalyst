package pages

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var evNow = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

// evRecAt serves the events page with the clock fixed.
func evRecAt(t *testing.T, store *fakeEventStore, target string, datastar bool) (int, string) {
	t.Helper()
	rec := serveMounted(t, anchorAdmin(), req{target: target, datastar: datastar},
		&Events{Events: store, Clients: newCliHarness().store, Shell: shellForTest(), Now: func() time.Time { return evNow }})
	return rec.Code, rec.Body.String()
}

func TestEventsWindowReachesTheRead(t *testing.T) {
	last := func(s *fakeEventStore) (since, until *time.Time) {
		require.NotEmpty(t, s.params)
		p := s.params[len(s.params)-1]
		return p.Since, p.Until
	}
	t.Run("default: the last 24 hours, no upper bound", func(t *testing.T) {
		store := newEvStore()
		code, body := evRecAt(t, store, "/ui/events", false)
		require.Equal(t, http.StatusOK, code)
		since, until := last(store)
		require.NotNil(t, since)
		assert.True(t, since.Equal(evNow.Add(-24*time.Hour)), "since %v", since)
		assert.Nil(t, until)
		mustContain(t, body, `data-testid="window-label">Showing the last 24 hours`, "default window", "No dates were chosen", "up to 7 days at once",
			`href="/ui/events?window=1h"`, `href="/ui/events?window=7d"`, ">Last hour<", ">Last 24 hours<", ">Last week<", `aria-current="true"`)
		mustNotContain(t, body, "window=3d", "window=31d")
	})
	t.Run("window=7d: a week back", func(t *testing.T) {
		store := newEvStore()
		_, body := evRecAt(t, store, "/ui/events?window=7d", false)
		since, until := last(store)
		assert.True(t, since.Equal(evNow.Add(-7*24*time.Hour)), "since %v", since)
		assert.Nil(t, until)
		mustContain(t, body, `data-testid="window-label">Showing the last 7 days`)
		mustNotContain(t, body, "default window")
	})
	t.Run("window=1h", func(t *testing.T) {
		store := newEvStore()
		evRecAt(t, store, "/ui/events?window=1h", false)
		since, _ := last(store)
		assert.True(t, since.Equal(evNow.Add(-time.Hour)))
	})
	t.Run("a retired preset is the default", func(t *testing.T) {
		store := newEvStore()
		evRecAt(t, store, "/ui/events?window=31d", false)
		since, _ := last(store)
		assert.True(t, since.Equal(evNow.Add(-24*time.Hour)))
	})
	t.Run("a custom minute range passes both bounds exactly", func(t *testing.T) {
		store := newEvStore()
		code, body := evRecAt(t, store, "/ui/events?from=2026-12-01T08:15&to=2026-12-03T09:45", false)
		require.Equal(t, http.StatusOK, code)
		since, until := last(store)
		require.NotNil(t, since)
		require.NotNil(t, until)
		assert.True(t, since.Equal(time.Date(2026, 12, 1, 8, 15, 0, 0, time.UTC)))
		assert.True(t, until.Equal(time.Date(2026, 12, 3, 9, 45, 0, 0, time.UTC)))
		mustContain(t, body, "Showing 2026-12-01 08:15 to 2026-12-03 09:45 UTC", `value="2026-12-01T08:15"`, `value="2026-12-03T09:45"`,
			`type="datetime-local"`, `form="ev-list"`)
		mustNotContain(t, body, "default window")
	})
	t.Run("a custom day range is whole UTC days", func(t *testing.T) {
		store := newEvStore()
		evRecAt(t, store, "/ui/events?from=2026-12-01&to=2026-12-02", false)
		since, until := last(store)
		assert.True(t, since.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)))
		assert.True(t, until.Equal(time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)))
	})
	t.Run("a week far back is allowed", func(t *testing.T) {
		store := newEvStore()
		code, _ := evRecAt(t, store, "/ui/events?from=2026-10-01&to=2026-10-07", false)
		assert.Equal(t, http.StatusOK, code)
	})
}

func TestEventsWindowTooWide(t *testing.T) {
	store := newEvStore()
	code, body := evRecAt(t, store, "/ui/events?from=2026-11-01&to=2026-11-09", false)
	assert.Equal(t, http.StatusBadRequest, code)
	assert.Contains(t, body, "At most 7 days can be shown at once")
	assert.Empty(t, store.params, "no list read")

	// On a live patch the form stays: the message is a flash, the page is not replaced.
	store = newEvStore()
	code, body = evRecAt(t, store, "/ui/events?from=2026-11-01&to=2026-11-09", true)
	assert.Equal(t, http.StatusOK, code)
	mustContain(t, body, "fc-flash-error", "At most 7 days can be shown at once")
	mustNotContain(t, body, `id="ev-table"`)
	assert.Empty(t, store.params)

	// until before since is refused too.
	store = newEvStore()
	code, _ = evRecAt(t, store, "/ui/events?from=2026-12-05T10:00&to=2026-12-05T09:00", false)
	assert.Equal(t, http.StatusBadRequest, code)
	assert.Empty(t, store.params)
}

func TestEventsWindowInTheURL(t *testing.T) {
	q := parseEvQuery(url.Values{"window": {"7d"}, "from": {"2026-12-01T08:15"}, "to": {"2026-12-03"}, "size": {"50"}})
	again := parseEvQuery(mustQuery(t, q.URL()))
	assert.Equal(t, q.URL(), again.URL())
	assert.Contains(t, q.URL(), "from=2026-12-01T08%3A15")
	assert.True(t, q.filtered())
	assert.False(t, parseEvQuery(nil).filtered())
	// Clear All drops the range, as the dispatch jobs page does.
	assert.Equal(t, "/ui/events?size=50", q.clearURL())
	// A preset link replaces chosen dates.
	assert.Equal(t, "/ui/events?size=50&window=1h", q.windowURL("1h"))
	// The default is the absence of a key.
	assert.Equal(t, "/ui/events?size=50", q.windowURL(""))
}

func TestEventsOlderLinkKeepsTheRange(t *testing.T) {
	store := newEvStore()
	for i := range 60 {
		e := ev("1EV"+strings.Repeat("0", 3)+string(rune('A'+i%26))+string(rune('a'+i/26)), "orders:sales:order:created", "", 10+i)
		store.events = append(store.events, e)
	}
	for _, target := range []string{
		"/ui/events?size=50&window=7d",
		"/ui/events?size=50&from=2026-10-01T00:00&to=2026-10-06T23:59",
	} {
		_, body := evRecAt(t, store, target, false)
		older := regexpFirst(t, body, `href="(/ui/events\?after=[^"]+)"`)
		want := mustQuery(t, strings.ReplaceAll(older, "&amp;", "&"))
		src := mustQuery(t, target)
		for _, k := range []string{"window", "from", "to"} {
			assert.Equal(t, src.Get(k), want.Get(k), "%s in the Older link of %s", k, target)
		}
	}
	// A short page has no Older link.
	_, body := evRecAt(t, newEvStore(), "/ui/events?window=7d", false)
	mustNotContain(t, body, "?after=")
}

// A drawer reached by its URL is a by-id read; the list behind it is the default window.
func TestEventDrawerListBehindIsTheDefaultWindow(t *testing.T) {
	store := newEvStore()
	code, _ := evRecAt(t, store, "/ui/events/0EVENTID0000001", false)
	require.Equal(t, http.StatusOK, code)
	require.NotEmpty(t, store.params)
	since := store.params[len(store.params)-1].Since
	require.NotNil(t, since)
	assert.True(t, since.Equal(evNow.Add(-24*time.Hour)))
}

func TestEventsPatchRefreshesTheWindowBar(t *testing.T) {
	_, body := evRecAt(t, newEvStore(), "/ui/events?window=7d", true)
	mustContain(t, body, `id="ev-window"`, "Showing the last 7 days", "history.replaceState")
}

// regexpFirst is the first capture group of re's first match in s.
func regexpFirst(t *testing.T, s, re string) string {
	t.Helper()
	m := regexp.MustCompile(re).FindStringSubmatch(s)
	require.Len(t, m, 2, "no match for %s", re)
	return m[1]
}
