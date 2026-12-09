//go:build integration

package pages

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/partitioninfo"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
)

// The page renders from the real catalog reader on a migrated database: the shipped tables are
// listed, a throwaway table with no partition for this month is flagged, and its detail opens.
func TestPartitionsPageOnAMigratedDatabase(t *testing.T) {
	ctx := context.Background()
	pool := testpg.ScratchDB(t, "ui_partitions")
	now := time.Now().UTC()
	lastMonth := time.Date(now.Year(), now.Month()-1, 1, 0, 0, 0, 0, time.UTC)
	for _, sql := range []string{
		`CREATE TABLE page_gap (id int, at timestamptz NOT NULL) PARTITION BY RANGE (at)`,
		fmt.Sprintf(`CREATE TABLE page_gap_old PARTITION OF page_gap FOR VALUES FROM ('%s 00:00:00+00') TO ('%s 00:00:00+00')`,
			lastMonth.Format(time.DateOnly), lastMonth.AddDate(0, 1, 0).Format(time.DateOnly)),
		`CREATE INDEX page_gap_at ON ONLY page_gap (at)`,
	} {
		_, err := pool.Exec(ctx, sql)
		require.NoError(t, err, sql)
	}

	page := &Partitions{Reader: partitioninfo.NewReader(pool), Shell: shellForTest()}
	body := serveMounted(t, anchorAdmin(), req{target: "/ui/partitions"}, page).Body.String()
	mustContain(t, body, `<h1 class="sr-only">Partitions</h1>`, `data-testid="partitions-callout"`, "page_gap")
	for _, table := range []string{"msg_events", "msg_dispatch_jobs", "usage_entries", "mail_messages", "iam_login_attempts", "fw_push_log", "page_gap"} {
		mustContain(t, rowOf(t, body, table), `href="/ui/partitions/`+table+`"`)
	}
	mustContain(t, rowOf(t, body, "page_gap"), `data-status="Current period missing"`, "MONTH")
	mustContain(t, rowOf(t, body, "iam_login_attempts"), "QUARTER", "Not managed by the stream manager")

	rec := serveMounted(t, anchorAdmin(), req{target: "/ui/partitions/page_gap"}, page)
	require.Equal(t, http.StatusOK, rec.Code)
	detail := rec.Body.String()
	mustContain(t, detail, `data-testid="partitions-detail"`, "page_gap_old", "PAST", "page_gap_at", "Invalid", "0 of 1", lastMonth.Format(time.DateOnly))
	if n := strings.Count(detail, `data-testid="partitions-partition-row"`); n != 1 {
		t.Errorf("%d partition rows, want 1", n)
	}

	missing := serveMounted(t, anchorAdmin(), req{target: "/ui/partitions/not_a_table"}, page)
	require.Equal(t, http.StatusNotFound, missing.Code)
	partition := serveMounted(t, anchorAdmin(), req{target: "/ui/partitions/page_gap_old"}, page)
	require.Equal(t, http.StatusNotFound, partition.Code, "a partition is not a table of the list")
}
