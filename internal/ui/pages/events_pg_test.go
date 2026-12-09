//go:build integration

package pages

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/event"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/event/eventtest"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
)

// The events page against Postgres (the API's reads): facets derived from
// the distinct types, the filtered list, keyset paging and the drawer.
func TestEventsPageAgainstPostgres(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	page := &Events{Events: event.NewRepository(pool), Clients: client.NewRepository(pool), Shell: shellForTest()}
	for i, typ := range []string{"uipgev:sales:order:created", "uipgev:sales:order:paid", "uipgev:crm:person:updated"} {
		_, err := pool.Exec(ctx, `INSERT INTO msg_events_read (id, type, source, subject, time, data, application, subdomain, aggregate, created_at)
			VALUES ($1, $2::text, 'svc', 'order/1', NOW(), '{"k":"<v>"}', split_part($2::text, ':', 1), split_part($2::text, ':', 2), split_part($2::text, ':', 3), NOW() - make_interval(secs => $3))`,
			"uipgev"+string(rune('a'+i)), typ, i)
		require.NoError(t, err)
	}
	eventtest.SyncTypesSeen(t, pool)
	do := func(q req) string {
		t.Helper()
		rec := serveMounted(t, anchorAdmin(), q, page)
		require.Equal(t, http.StatusOK, rec.Code, "%s: %s", q.target, rec.Body.String())
		return rec.Body.String()
	}
	list := do(req{target: "/ui/events?applications=uipgev&subdomains=sales"})
	assert.Contains(t, list, "uipgeva")
	assert.Contains(t, list, "uipgevb")
	assert.NotContains(t, list, "uipgevc")
	assert.Contains(t, list, `value="uipgev:sales:order:paid"`)
	assert.NotContains(t, list, `value="uipgev:crm:person:updated"`, "types narrowed by the chosen subdomain")

	paged := do(req{target: "/ui/events?applications=uipgev&size=50"})
	assert.Contains(t, paged, "Showing the 3 most recent events")

	drawer := do(req{target: "/ui/events/uipgeva", datastar: true})
	assert.Contains(t, drawer, "uipgev:sales:order:created")
	assert.Contains(t, drawer, "&#34;k&#34;: &#34;&lt;v&gt;&#34;")
}

// The events list is held to its window: 24 hours unless a range is chosen,
// which may sit anywhere in the retention.
func TestEventsPageWindowAgainstPostgres(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	page := &Events{Events: event.NewRepository(pool), Clients: client.NewRepository(pool), Shell: shellForTest()}

	now := time.Now().UTC()
	old := now.AddDate(0, 0, -20)
	// The 20-day-old row may fall in a month with no partition yet.
	start := time.Date(old.Year(), old.Month(), 1, 0, 0, 0, 0, time.UTC)
	_, err := pool.Exec(ctx, fmt.Sprintf(`CREATE TABLE IF NOT EXISTS msg_events_read_%s PARTITION OF msg_events_read FOR VALUES FROM ('%s') TO ('%s')`,
		start.Format("2006_01"), start.Format(time.DateOnly), start.AddDate(0, 1, 0).Format(time.DateOnly)))
	require.NoError(t, err)

	for _, row := range []struct {
		id   string
		ago  time.Duration
		note string
	}{{"uiwinhour0001", time.Hour, "1 hour"}, {"uiwinday30001", 3 * 24 * time.Hour, "3 days"}, {"uiwinday20001", 20 * 24 * time.Hour, "20 days"}} {
		_, err := pool.Exec(ctx, `INSERT INTO msg_events_read (id, type, source, subject, time, data, application, subdomain, aggregate, created_at)
			VALUES ($1, 'uiwin:sales:order:created', 'svc', $2, NOW(), '{}', 'uiwin', 'sales', 'order', NOW() - make_interval(secs => $3))`,
			row.id, row.note, row.ago.Seconds())
		require.NoError(t, err)
	}
	eventtest.SyncTypesSeen(t, pool)

	listed := func(target string) []string {
		t.Helper()
		rec := serveMounted(t, anchorAdmin(), req{target: target}, page)
		require.Equal(t, http.StatusOK, rec.Code, "%s: %s", target, rec.Body.String())
		var out []string
		for _, id := range []string{"uiwinhour0001", "uiwinday30001", "uiwinday20001"} {
			if strings.Contains(rec.Body.String(), `href="/ui/events/`+id+`"`) {
				out = append(out, id)
			}
		}
		return out
	}
	assert.Equal(t, []string{"uiwinhour0001"}, listed("/ui/events?applications=uiwin"), "default: the last 24 hours")
	assert.Equal(t, []string{"uiwinhour0001", "uiwinday30001"}, listed("/ui/events?applications=uiwin&window=7d"))

	day := old.Format(time.DateOnly)
	assert.Equal(t, []string{"uiwinday20001"}, listed("/ui/events?applications=uiwin&from="+day+"&to="+day), "a day range around the old row")
	minute := old.Format("2006-01-02T15:04")
	assert.Equal(t, []string{"uiwinday20001"}, listed("/ui/events?applications=uiwin&from="+old.Add(-time.Hour).Format("2006-01-02T15:04")+"&to="+old.Add(time.Hour).Format("2006-01-02T15:04")),
		"a minute range around the old row (%s)", minute)

	// A range wider than the week is refused, not clipped.
	rec := serveMounted(t, anchorAdmin(), req{target: "/ui/events?applications=uiwin&from=" + old.AddDate(0, 0, -10).Format(time.DateOnly) + "&to=" + day}, page)
	assert.Equal(t, http.StatusBadRequest, rec.Code)

	// A from alone, far back, is the week from it: the old row lies in the
	// week that starts two days before it, and not in the one that starts
	// ten days before.
	assert.Equal(t, []string{"uiwinday20001"}, listed("/ui/events?applications=uiwin&from="+old.AddDate(0, 0, -2).Format(time.DateOnly)), "the week from a start date")
	assert.Empty(t, listed("/ui/events?applications=uiwin&from="+old.AddDate(0, 0, -10).Format(time.DateOnly)), "a week that ends before the old row")
}
