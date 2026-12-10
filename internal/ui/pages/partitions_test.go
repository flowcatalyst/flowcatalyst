package pages

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/partitioninfo"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
)

// partNow is the clock of the page tests.
var partNow = time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)

type fakePartitions struct {
	tables  []partitioninfo.Table
	details map[string]*partitioninfo.TableDetail
	err     error
}

func (f *fakePartitions) Tables(context.Context, time.Time) ([]partitioninfo.Table, error) {
	return f.tables, f.err
}

func (f *fakePartitions) Table(_ context.Context, name string, _ time.Time) (*partitioninfo.TableDetail, error) {
	return f.details[name], f.err
}

func day(s string) *time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return &t
}

func partTable(name string, cov partitioninfo.Coverage) partitioninfo.Table {
	return partitioninfo.Table{
		Name: name, KeyDef: "RANGE (created_at)", Granularity: partitioninfo.GranularityMonth, Partitions: 4,
		Earliest: day("2026-06-01"), Latest: day("2026-10-01"), EstRows: 1234567, RowsKnown: true, TotalBytes: 5 << 20, Coverage: cov,
	}
}

func managed(t partitioninfo.Table, ok bool, errText string) partitioninfo.Table {
	t.Pass = &partitioninfo.PassRecord{
		Granularity: "MONTH", RetentionDays: 90, Ahead: 3, TickSeconds: 86400, EndedAt: partNow.Add(-time.Hour),
		OK: ok, Error: errText, Created: 2, Dropped: 1,
	}
	return t
}

func newPartitionsFake() *fakePartitions {
	idx := managed(partTable("mail_messages", partitioninfo.CoverageOK), true, "")
	idx.IndexProblems = 1
	cur := managed(partTable("usage_entries", partitioninfo.CoverageCurrentMissing), false, `create partition "usage_entries_2026_06": overlap <x>`)
	cur.RowsKnown, cur.EstRows = false, 0
	f := &fakePartitions{tables: []partitioninfo.Table{
		managed(partTable("msg_events", partitioninfo.CoverageOK), true, ""),
		managed(partTable("msg_dispatch_jobs", partitioninfo.CoverageNextMissing), true, ""),
		cur, idx,
		partTable("fw_push_log", partitioninfo.CoverageOK), // kept by the push gateway: no record
	}}
	d := &partitioninfo.TableDetail{Table: cur, PartitionList: []partitioninfo.Partition{
		{
			Name: "usage_entries_2026_07", From: day("2026-07-01"), To: day("2026-08-01"), Position: partitioninfo.PositionFuture,
			EstRows: 10, RowsKnown: true, HeapBytes: 8192, IndexBytes: 16384, TotalBytes: 24576, DueToDrop: day("2026-10-30"),
		},
		{Name: "usage_entries_odd", RawBound: "FOR VALUES IN ('a')", Position: partitioninfo.PositionUnknown, DetachPending: true},
		{Name: "usage_entries_default", RawBound: "DEFAULT", Position: partitioninfo.PositionDefault, RowsKnown: false},
	}, Indexes: []partitioninfo.Index{
		{Name: "usage_entries_pkey", Valid: true, Attached: 3, Partitions: 3},
		{Name: "usage_entries_client_idx", Valid: false, Attached: 1, Partitions: 3},
	}, ChildProblems: []partitioninfo.ChildIndexProblem{
		{Partition: "usage_entries_2026_07", Index: "usage_entries_2026_07_loose", Valid: true, Ready: true, Attached: false},
	}}
	d.HasDefault = true
	f.details = map[string]*partitioninfo.TableDetail{"usage_entries": d}
	return f
}

func partitionsRec(t *testing.T, f *fakePartitions, ac *auth.AuthContext, q req, status int) string {
	t.Helper()
	page := &Partitions{Reader: f, Shell: shellForTest(), Now: func() time.Time { return partNow }}
	rec := serveMounted(t, ac, q, page)
	if rec.Code != status {
		t.Errorf("%s: status %d, want %d", q.target, rec.Code, status)
	}
	return rec.Body.String()
}

// rowOf is the markup of the list row for table.
func rowOf(t *testing.T, body, table string) string {
	t.Helper()
	marker := `data-table="` + table + `" data-testid="partitions-row"`
	_, rest, ok := strings.Cut(body, marker)
	if !ok {
		t.Fatalf("no row for %s", table)
	}
	row, _, _ := strings.Cut(rest, `data-testid="partitions-row"`) // up to the next row
	return row
}

func TestPartitionsListShowsEveryTableWithItsStatus(t *testing.T) {
	body := partitionsRec(t, newPartitionsFake(), anchorAdmin(), req{target: "/ui/partitions"}, http.StatusOK)
	mustContain(t, body, "<title>Partitions · FlowCatalyst</title>", `<h1 class="sr-only">Partitions</h1>`,
		`href="/ui/partitions" class="fc-nav-item" title="Partitions" aria-current="page"`)
	if n := strings.Count(body, `data-testid="partitions-row"`); n != 5 {
		t.Fatalf("%d rows, want 5", n)
	}
	mustContain(t, body, `data-testid="partitions-totals"`, "5 partitioned tables, 20 partitions, 25.0 MiB in total")

	for table, status := range map[string]string{
		"msg_events":        `data-status="OK"`,
		"msg_dispatch_jobs": `data-status="Next period missing"`,
		"usage_entries":     `data-status="Current period missing"`,
		"mail_messages":     `data-status="Index problem"`,
		"fw_push_log":       `data-status="OK"`,
	} {
		row := rowOf(t, body, table)
		mustContain(t, row, `data-testid="partitions-status" `+status)
	}
	// Severity follows the state: success, warning, danger, warning, success.
	mustContain(t, rowOf(t, body, "msg_events"), "fc-tag-success")
	mustContain(t, rowOf(t, body, "msg_dispatch_jobs"), "fc-tag-warn")
	mustContain(t, rowOf(t, body, "usage_entries"), "fc-tag-danger")
	mustContain(t, rowOf(t, body, "mail_messages"), "fc-tag-warn")

	events := rowOf(t, body, "msg_events")
	mustContain(t, events, "RANGE (created_at)", "MONTH", "2026-06-01 to 2026-10-01", "1,234,567", "5.0 MiB", "90 days, 3 ahead", `href="/ui/partitions/msg_events"`, `datetime="2026-06-15T09:00:00Z"`)
	// Rows of a table never analysed, and a table the stream manager does not keep.
	mustContain(t, rowOf(t, body, "usage_entries"), "unknown")
	mustContain(t, rowOf(t, body, "fw_push_log"), "Not managed by the stream manager")
	mustNotContain(t, events, "Not managed by the stream manager")
	// A failed pass shows an error badge carrying the text.
	failed := rowOf(t, body, "usage_entries")
	mustContain(t, failed, `data-testid="partitions-pass-error"`, "Failed", "overlap &lt;x&gt;")
	mustNotContain(t, events, "partitions-pass-error")

	// The callout names the tables that need attention, and only them.
	_, callout, ok := strings.Cut(body, `data-testid="partitions-callout"`)
	if !ok {
		t.Fatal("no callout although tables are not OK")
	}
	callout, _, _ = strings.Cut(callout, `fc-card-flush`)
	mustContain(t, callout, "msg_dispatch_jobs", "usage_entries", "mail_messages", "border-destructive/50")
	mustNotContain(t, callout, "msg_events", "fw_push_log")
}

func TestPartitionsCalloutOnlyWhenSomethingIsNotOK(t *testing.T) {
	f := &fakePartitions{tables: []partitioninfo.Table{
		managed(partTable("msg_events", partitioninfo.CoverageOK), true, ""),
		partTable("fw_push_log", partitioninfo.CoverageOK),
	}}
	body := partitionsRec(t, f, anchorAdmin(), req{target: "/ui/partitions"}, http.StatusOK)
	mustNotContain(t, body, `data-testid="partitions-callout"`, "need attention")

	// A table that cannot be assessed is not an alarm.
	f.tables = append(f.tables, partTable("raw_list", partitioninfo.CoverageUnknown))
	body = partitionsRec(t, f, anchorAdmin(), req{target: "/ui/partitions"}, http.StatusOK)
	mustNotContain(t, body, `data-testid="partitions-callout"`)
	mustContain(t, rowOf(t, body, "raw_list"), `data-status="Not assessed"`)

	// One failing table raises it, as a warning for a next period and a danger for the current.
	f.tables[0].Coverage = partitioninfo.CoverageNextMissing
	body = partitionsRec(t, f, anchorAdmin(), req{target: "/ui/partitions"}, http.StatusOK)
	_, callout, _ := strings.Cut(body, `data-testid="partitions-callout"`)
	callout, _, _ = strings.Cut(callout, `fc-card-flush`)
	mustContain(t, callout, "msg_events", "border-warning/50")
	mustNotContain(t, callout, "border-destructive/50")
	f.tables[1].Coverage = partitioninfo.CoverageCurrentMissing
	body = partitionsRec(t, f, anchorAdmin(), req{target: "/ui/partitions"}, http.StatusOK)
	_, callout, _ = strings.Cut(body, `data-testid="partitions-callout"`)
	callout, _, _ = strings.Cut(callout, `fc-card-flush`)
	mustContain(t, callout, "msg_events, fw_push_log", "border-destructive/50")

	// A failed manager pass or stuck DetachPending raises attention even while Coverage is OK.
	f2 := &fakePartitions{tables: []partitioninfo.Table{
		managed(partTable("pass_fail", partitioninfo.CoverageOK), false, "drop failed"),
		func() partitioninfo.Table {
			tb := managed(partTable("stuck_detach", partitioninfo.CoverageOK), true, "")
			tb.DetachPending = 1
			return tb
		}(),
	}}
	body = partitionsRec(t, f2, anchorAdmin(), req{target: "/ui/partitions"}, http.StatusOK)
	mustContain(t, rowOf(t, body, "pass_fail"), `data-status="Last pass failed"`, "fc-tag-warn")
	mustContain(t, rowOf(t, body, "stuck_detach"), `data-status="Detach pending"`, "fc-tag-warn")
	_, callout, _ = strings.Cut(body, `data-testid="partitions-callout"`)
	callout, _, _ = strings.Cut(callout, `fc-card-flush`)
	mustContain(t, callout, "pass_fail, stuck_detach", "border-warning/50")
}

// A table with no partitions that the stream manager does not own (the push log while the push
// gateway is off) has no writer: it is shown as such and raises no alarm. A managed table with no
// partitions is an alarm.
func TestPartitionsEmptyUnmanagedTableIsNotAnAlarm(t *testing.T) {
	empty := partTable("fw_push_log", partitioninfo.CoverageCurrentMissing)
	empty.Partitions, empty.Earliest, empty.Latest = 0, nil, nil
	managedEmpty := managed(partTable("msg_events", partitioninfo.CoverageCurrentMissing), true, "")
	managedEmpty.Partitions, managedEmpty.Earliest, managedEmpty.Latest = 0, nil, nil

	f := &fakePartitions{tables: []partitioninfo.Table{empty}}
	body := partitionsRec(t, f, anchorAdmin(), req{target: "/ui/partitions"}, http.StatusOK)
	mustContain(t, rowOf(t, body, "fw_push_log"), `data-status="No partitions"`)
	mustNotContain(t, body, `data-testid="partitions-callout"`)

	f = &fakePartitions{tables: []partitioninfo.Table{empty, managedEmpty}}
	body = partitionsRec(t, f, anchorAdmin(), req{target: "/ui/partitions"}, http.StatusOK)
	mustContain(t, rowOf(t, body, "msg_events"), `data-status="Current period missing"`)
	_, callout, _ := strings.Cut(body, `data-testid="partitions-callout"`)
	callout, _, _ = strings.Cut(callout, `fc-card-flush`)
	mustContain(t, callout, "msg_events", "border-destructive/50")
	mustNotContain(t, callout, "fw_push_log")
}

// A bound is shown as a date when it is midnight UTC and with its time when it is not (a
// partition created in a session of another time zone); the manager's interval in whole units.
func TestPartitionsBoundsAndInterval(t *testing.T) {
	midnight := time.Date(2027, 4, 1, 0, 0, 0, 0, time.UTC)
	shifted := time.Date(2027, 3, 31, 23, 0, 0, 0, time.UTC)
	if got := partDay(&midnight); got != "2027-04-01" {
		t.Errorf("midnight bound: %q", got)
	}
	if got := partDay(&shifted); got != "2027-03-31 23:00" {
		t.Errorf("shifted bound: %q", got)
	}
	if got := partCovers(&shifted, &midnight); got != "2027-03-31 23:00 to 2027-04-01" {
		t.Errorf("covers: %q", got)
	}
	for seconds, want := range map[int]string{86400: "24 hours", 3600: "1 hour", 1800: "30 minutes", 90: "90 seconds"} {
		if got := partTick(seconds); got != want {
			t.Errorf("partTick(%d) = %q, want %q", seconds, got, want)
		}
	}
}

func TestPartitionsDetail(t *testing.T) {
	f := newPartitionsFake()
	body := partitionsRec(t, f, anchorAdmin(), req{target: "/ui/partitions/usage_entries"}, http.StatusOK)
	mustContain(t, body, `<aside id="partitions-drawer"`, `{selPartition: &#39;usage_entries&#39;}`, `data-testid="partitions-detail"`)
	assertDetail(t, body)

	// The drawer's own request carries only the drawer.
	live := partitionsRec(t, f, anchorAdmin(), req{target: "/ui/partitions/usage_entries", datastar: true}, http.StatusOK)
	mustContain(t, live, "data: selector #partitions-drawer\n")
	mustNotContain(t, live, `data-testid="partitions-row"`)
	assertDetail(t, live)
}

func assertDetail(t *testing.T, body string) {
	t.Helper()
	mustContain(t, body, "RANGE (created_at)", "Default partition", "90 days", "Partitions created ahead", "24 hours", "2 / 1",
		`data-testid="partitions-error"`, "overlap &lt;x&gt;", `data-status="Current period missing"`)
	if n := strings.Count(body, `data-testid="partitions-partition-row"`); n != 3 {
		t.Errorf("%d partition rows, want 3", n)
	}
	// Newest first, the DEFAULT partition last; each with its position, size and due date.
	mustContain(t, body, "usage_entries_2026_07", "FUTURE", "2026-10-30", "24.0 KiB", "8.0 KiB", "16.0 KiB", "Detach pending",
		"FOR VALUES IN (&#39;a&#39;)", "DEFAULT")
	if strings.Index(body, "usage_entries_2026_07") > strings.Index(body, "usage_entries_default") {
		t.Error("the DEFAULT partition should come last")
	}
	if n := strings.Count(body, `data-testid="partitions-index-row"`); n != 2 {
		t.Errorf("%d index rows, want 2", n)
	}
	mustContain(t, body, "usage_entries_pkey", "3 of 3", "usage_entries_client_idx", "1 of 3", "Invalid", `data-ok="false"`, `data-ok="true"`)
	mustContain(t, body, `data-testid="partitions-child-problems"`, "usage_entries_2026_07_loose", "not attached to an index of the parent table")
}

func TestPartitionsDetailWithoutAProblemListsNone(t *testing.T) {
	f := newPartitionsFake()
	d := f.details["usage_entries"]
	d.ChildProblems = nil
	d.Pass = nil
	body := partitionsRec(t, f, anchorAdmin(), req{target: "/ui/partitions/usage_entries"}, http.StatusOK)
	mustNotContain(t, body, "partitions-child-problems", "partitions-error")
	mustContain(t, body, "Not managed by the stream manager")
}

func TestPartitionsUnknownTableIsNotFound(t *testing.T) {
	f := newPartitionsFake()
	for _, target := range []string{
		"/ui/partitions/no_such_table", "/ui/partitions/msg_events", // a parent the reader does not return a detail for
		"/ui/partitions/x%27%29%3Balert", "/ui/partitions/a%20b", "/ui/partitions/1abc",
	} {
		partitionsRec(t, f, anchorAdmin(), req{target: target}, http.StatusNotFound)
	}
	mustContain(t, partitionsRec(t, f, anchorAdmin(), req{target: "/ui/partitions/no_such_table", datastar: true}, http.StatusOK), "fc-flash-error")
}

func TestPartitionsReaderFailureIsAnErrorPage(t *testing.T) {
	f := newPartitionsFake()
	f.err = context.DeadlineExceeded
	partitionsRec(t, f, anchorAdmin(), req{target: "/ui/partitions"}, http.StatusInternalServerError)
	partitionsRec(t, f, anchorAdmin(), req{target: "/ui/partitions/usage_entries"}, http.StatusInternalServerError)
}

// The page has no permission of its own: an anchor user sees it whatever they hold, as the other
// anchor-only operator pages; a client-scoped user is refused, however much they hold.
func TestPartitionsAccessIsAnchorOnly(t *testing.T) {
	f := newPartitionsFake()
	anchorNoPerms := &auth.AuthContext{PrincipalID: "p", Scope: auth.ScopeAnchor, Roles: []string{"r"}, PrincipalType: auth.PrincipalTypeUser}
	client := &auth.AuthContext{
		PrincipalID: "p", Scope: auth.ScopeClient, Clients: []string{"clt_1"}, Roles: []string{"platform:super-admin"},
		Permissions: []string{"platform:*:*:*"}, PrincipalType: auth.PrincipalTypeUser,
	}
	for _, target := range []string{"/ui/partitions", "/ui/partitions/usage_entries"} {
		partitionsRec(t, f, anchorAdmin(), req{target: target}, http.StatusOK)
		partitionsRec(t, f, anchorNoPerms, req{target: target}, http.StatusOK)
		partitionsRec(t, f, client, req{target: target}, http.StatusForbidden)
		partitionsRec(t, f, nil, req{target: target}, http.StatusForbidden)
		mustContain(t, partitionsRec(t, f, client, req{target: target, datastar: true}, http.StatusOK), "fc-flash-error")
	}
	body := partitionsRec(t, f, client, req{target: "/ui/partitions"}, http.StatusForbidden)
	mustNotContain(t, body, "msg_events", "usage_entries")
}

func TestPartitionsSizes(t *testing.T) {
	for in, want := range map[int64]string{0: "0 B", 1023: "1023 B", 1024: "1.0 KiB", 5 << 20: "5.0 MiB", 3 << 30: "3.0 GiB", 1536: "1.5 KiB"} {
		if got := byteSize(in); got != want {
			t.Errorf("byteSize(%d) = %q, want %q", in, got, want)
		}
	}
}
