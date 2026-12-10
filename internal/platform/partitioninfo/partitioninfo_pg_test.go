//go:build integration

package partitioninfo

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/stream"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
)

func TestMain(m *testing.M) { testpg.RunMain(m) }

// fixedNow is the time every reader call is judged against, so no test depends on the wall clock.
var fixedNow = time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)

// utc is a bound literal that means the same instant whatever the session's time zone.
func utc(t time.Time) string { return t.Format("2006-01-02") + " 00:00:00+00" }

func exec(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	_, err := pool.Exec(context.Background(), sql, args...)
	require.NoError(t, err, sql)
}

// monthly creates a throwaway range-partitioned table with one monthly partition per month in
// months ("2026-06" style), named <table>_<yyyy_mm>.
func monthly(t *testing.T, pool *pgxpool.Pool, table string, months ...string) {
	t.Helper()
	exec(t, pool, fmt.Sprintf(`CREATE TABLE %s (id int, at timestamptz NOT NULL) PARTITION BY RANGE (at)`, table))
	for _, m := range months {
		start, err := time.Parse("2006-01", m)
		require.NoError(t, err)
		exec(t, pool, fmt.Sprintf(`CREATE TABLE %s_%s PARTITION OF %s FOR VALUES FROM ('%s') TO ('%s')`,
			table, start.Format("2006_01"), table, utc(start), utc(start.AddDate(0, 1, 0))))
	}
}

func detail(t *testing.T, r *Reader, name string) *TableDetail {
	t.Helper()
	d, err := r.Table(context.Background(), name, fixedNow)
	require.NoError(t, err)
	require.NotNil(t, d, name)
	return d
}

// Every partitioned parent the platform ships is listed: the stream manager's tables, the login
// attempts table and the push log. A new partitioned table must be added here on purpose.
func TestTables_ListsEveryParentThePlatformShips(t *testing.T) {
	pool := testpg.ScratchDB(t, "pinfo_list")
	tables, err := NewReader(pool).Tables(context.Background(), fixedNow)
	require.NoError(t, err)

	var got []string
	for _, tb := range tables {
		got = append(got, tb.Name)
	}
	want := append([]string{"iam_login_attempts", "fw_push_log"}, stream.PartitionedTables...)
	slices.Sort(want)
	assert.Equal(t, want, got, "the partitioned parents of a migrated schema, sorted by name")
}

func TestTables_Granularity(t *testing.T) {
	pool := testpg.ScratchDB(t, "pinfo_gran")
	// The push log's partitions belong to the gateway's manager; a migrated schema holds none.
	exec(t, pool, `CREATE TABLE fw_push_log_d1 PARTITION OF fw_push_log FOR VALUES FROM ('2026-06-14 00:00:00+00') TO ('2026-06-15 00:00:00+00')`)
	exec(t, pool, `CREATE TABLE fw_push_log_d2 PARTITION OF fw_push_log FOR VALUES FROM ('2026-06-15 00:00:00+00') TO ('2026-06-16 00:00:00+00')`)
	r := NewReader(pool)

	assert.Equal(t, GranularityMonth, detail(t, r, "msg_events").Granularity)
	push := detail(t, r, "fw_push_log")
	assert.Equal(t, GranularityDay, push.Granularity)
	assert.Equal(t, 2, push.Partitions)
	assert.Equal(t, "RANGE (logged_at)", push.KeyDef)
	login := detail(t, r, "iam_login_attempts")
	assert.Equal(t, GranularityQuarter, login.Granularity)
	assert.True(t, login.HasDefault, "the login attempts table keeps a DEFAULT partition")
	assert.False(t, detail(t, r, "msg_events").HasDefault)
}

func TestCoverage(t *testing.T) {
	pool := testpg.ScratchDB(t, "pinfo_cover")
	monthly(t, pool, "cov_past", "2026-04", "2026-05")
	monthly(t, pool, "cov_nonext", "2026-05", "2026-06")
	monthly(t, pool, "cov_ok", "2026-06", "2026-07")
	monthly(t, pool, "cov_gap", "2026-04")
	exec(t, pool, `CREATE TABLE cov_gap_default PARTITION OF cov_gap DEFAULT`)
	monthly(t, pool, "cov_empty")
	monthly(t, pool, "cov_nextgap", "2026-06", "2026-08") // July is missing
	r := NewReader(pool)

	cases := map[string]Coverage{
		"cov_past":    CoverageCurrentMissing,
		"cov_nonext":  CoverageNextMissing,
		"cov_ok":      CoverageOK,
		"cov_gap":     CoverageOK,
		"cov_empty":   CoverageCurrentMissing,
		"cov_nextgap": CoverageNextMissing,
	}
	for name, want := range cases {
		assert.Equal(t, want, detail(t, r, name).Coverage, name)
	}
	assert.True(t, detail(t, r, "cov_gap").HasDefault, "a default partition makes a gap non-fatal but stays visible")

	// The summary list agrees with the detail.
	tables, err := r.Tables(context.Background(), fixedNow)
	require.NoError(t, err)
	byName := map[string]Table{}
	for _, tb := range tables {
		byName[tb.Name] = tb
	}
	assert.Equal(t, CoverageCurrentMissing, byName["cov_past"].Coverage)
	assert.Equal(t, CoverageOK, byName["cov_ok"].Coverage)

	// The same table, judged a month later, has lost its next period.
	later, err := r.Table(context.Background(), "cov_ok", time.Date(2026, 7, 2, 0, 0, 0, 0, time.UTC))
	require.NoError(t, err)
	assert.Equal(t, CoverageNextMissing, later.Coverage)
}

func TestGranularity_MixedAndBounds(t *testing.T) {
	pool := testpg.ScratchDB(t, "pinfo_mixed")
	monthly(t, pool, "mix_t", "2026-06")
	exec(t, pool, `CREATE TABLE mix_t_day PARTITION OF mix_t FOR VALUES FROM ('2026-07-01 00:00:00+00') TO ('2026-07-02 00:00:00+00')`)
	exec(t, pool, `CREATE TABLE odd_t (id int, at timestamptz NOT NULL) PARTITION BY RANGE (at)`)
	exec(t, pool, `CREATE TABLE odd_t_p PARTITION OF odd_t FOR VALUES FROM ('2026-06-01 00:00:00+00') TO ('2026-06-04 00:00:00+00')`)
	r := NewReader(pool)

	mix := detail(t, r, "mix_t")
	assert.Equal(t, GranularityMixed, mix.Granularity)
	require.NotNil(t, mix.Earliest)
	require.NotNil(t, mix.Latest)
	assert.Equal(t, time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC), *mix.Earliest)
	assert.Equal(t, time.Date(2026, 7, 2, 0, 0, 0, 0, time.UTC), *mix.Latest)
	assert.Equal(t, GranularityOther, detail(t, r, "odd_t").Granularity, "one width that is none of the calendar ones")
}

// The bounds print in the session's time zone; the reader reads them in UTC whatever it is. A zone
// shows the difference twice: a modern bound prints at the zone's offset, and a bound from before
// standard time prints with an offset in seconds that no timestamp layout of the reader accepts.
func TestBounds_AreUTCWhateverTheSessionZone(t *testing.T) {
	pool := testpg.ScratchDBWith(t, "pinfo_tz", map[string]string{"TimeZone": "Europe/Amsterdam"})
	monthly(t, pool, "tz_t", "1850-01", "2026-06", "2026-07")

	var zone string
	require.NoError(t, pool.QueryRow(context.Background(), `SHOW TimeZone`).Scan(&zone))
	require.Equal(t, "Europe/Amsterdam", zone, "the pool's session runs in another zone")
	var modern, historic string
	require.NoError(t, pool.QueryRow(context.Background(),
		`SELECT pg_get_expr(relpartbound, oid) FROM pg_class WHERE relname = 'tz_t_2026_06'`).Scan(&modern))
	require.NoError(t, pool.QueryRow(context.Background(),
		`SELECT pg_get_expr(relpartbound, oid) FROM pg_class WHERE relname = 'tz_t_1850_01'`).Scan(&historic))
	require.Contains(t, modern, "02:00:00+02", "without the reader's own setting a bound is local time: "+modern)
	require.Regexp(t, `\+\d\d:\d\d:\d\d'`, historic, "an offset in seconds: "+historic)

	d := detail(t, NewReader(pool), "tz_t")
	require.Len(t, d.PartitionList, 3)
	byName := map[string]Partition{}
	for _, p := range d.PartitionList {
		byName[p.Name] = p
	}
	june := byName["tz_t_2026_06"]
	require.NotNil(t, june.From)
	assert.Equal(t, time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC), *june.From)
	assert.Equal(t, time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC), *june.To)
	old := byName["tz_t_1850_01"]
	require.NotNil(t, old.From, "a bound from before standard time (1850) still parses: "+old.RawBound)
	assert.Equal(t, time.Date(1850, 1, 1, 0, 0, 0, 0, time.UTC), *old.From)
	assert.Equal(t, GranularityMonth, d.Granularity)
	assert.Equal(t, CoverageOK, d.Coverage)
}

func TestIndexes_AttachedOnEveryPartition(t *testing.T) {
	pool := testpg.ScratchDB(t, "pinfo_idx")
	monthly(t, pool, "ix_t", "2026-06", "2026-07")
	exec(t, pool, `CREATE INDEX ix_t_at ON ONLY ix_t (at)`)
	r := NewReader(pool)

	d := detail(t, r, "ix_t")
	require.Len(t, d.Indexes, 1)
	assert.Equal(t, Index{Name: "ix_t_at", Valid: false, Attached: 0, Partitions: 2}, d.Indexes[0])
	assert.Equal(t, 1, d.IndexProblems)

	exec(t, pool, `CREATE INDEX ix_t_jun ON ix_t_2026_06 (at)`)
	d = detail(t, r, "ix_t")
	require.Len(t, d.ChildProblems, 1, "a partition's own index that no parent index owns is reported")
	assert.Equal(t, ChildIndexProblem{Partition: "ix_t_2026_06", Index: "ix_t_jun", Valid: true, Ready: true, Attached: false}, d.ChildProblems[0])

	exec(t, pool, `ALTER INDEX ix_t_at ATTACH PARTITION ix_t_jun`)
	d = detail(t, r, "ix_t")
	assert.Equal(t, Index{Name: "ix_t_at", Valid: false, Attached: 1, Partitions: 2}, d.Indexes[0])
	assert.Empty(t, d.ChildProblems)

	exec(t, pool, `CREATE INDEX ix_t_jul ON ix_t_2026_07 (at)`)
	exec(t, pool, `ALTER INDEX ix_t_at ATTACH PARTITION ix_t_jul`)
	d = detail(t, r, "ix_t")
	assert.Equal(t, Index{Name: "ix_t_at", Valid: true, Attached: 2, Partitions: 2}, d.Indexes[0])
	assert.True(t, d.Indexes[0].OK())
	assert.Zero(t, d.IndexProblems)
}

// A bound that is not a timestamp range (a list, hash or integer range) must not fail the page: the
// raw text is carried and no range or coverage is claimed.
func TestUnparseableBoundsDoNotFail(t *testing.T) {
	pool := testpg.ScratchDB(t, "pinfo_raw")
	exec(t, pool, `CREATE TABLE raw_list (id int, kind text NOT NULL) PARTITION BY LIST (kind)`)
	exec(t, pool, `CREATE TABLE raw_list_a PARTITION OF raw_list FOR VALUES IN ('a', 'b')`)
	exec(t, pool, `CREATE TABLE raw_hash (id int) PARTITION BY HASH (id)`)
	exec(t, pool, `CREATE TABLE raw_hash_0 PARTITION OF raw_hash FOR VALUES WITH (MODULUS 2, REMAINDER 0)`)
	exec(t, pool, `CREATE TABLE raw_int (id int NOT NULL) PARTITION BY RANGE (id)`)
	exec(t, pool, `CREATE TABLE raw_int_1 PARTITION OF raw_int FOR VALUES FROM (1) TO (100)`)
	exec(t, pool, `CREATE TABLE raw_int_2 PARTITION OF raw_int FOR VALUES FROM (100) TO (MAXVALUE)`)
	// A partition that is itself partitioned is listed, not entered.
	exec(t, pool, `CREATE TABLE raw_sub (id int, at timestamptz NOT NULL) PARTITION BY RANGE (at)`)
	exec(t, pool, `CREATE TABLE raw_sub_1 PARTITION OF raw_sub FOR VALUES FROM ('2026-06-01 00:00:00+00') TO ('2026-07-01 00:00:00+00') PARTITION BY HASH (id)`)
	exec(t, pool, `CREATE TABLE raw_sub_1_0 PARTITION OF raw_sub_1 FOR VALUES WITH (MODULUS 1, REMAINDER 0)`)
	r := NewReader(pool)

	list := detail(t, r, "raw_list")
	require.Len(t, list.PartitionList, 1)
	assert.Equal(t, "FOR VALUES IN ('a', 'b')", list.PartitionList[0].RawBound)
	assert.Nil(t, list.PartitionList[0].From)
	assert.Equal(t, PositionUnknown, list.PartitionList[0].Position)
	assert.Equal(t, GranularityUnknown, list.Granularity)
	assert.Equal(t, CoverageUnknown, list.Coverage)

	hash := detail(t, r, "raw_hash")
	assert.Equal(t, "FOR VALUES WITH (modulus 2, remainder 0)", hash.PartitionList[0].RawBound)
	assert.Equal(t, CoverageUnknown, hash.Coverage)

	ints := detail(t, r, "raw_int")
	require.Len(t, ints.PartitionList, 2)
	assert.Equal(t, "FOR VALUES FROM (1) TO (100)", ints.PartitionList[0].RawBound, "no range: by name")
	assert.Equal(t, "FOR VALUES FROM (100) TO (MAXVALUE)", ints.PartitionList[1].RawBound)
	assert.Equal(t, GranularityUnknown, ints.Granularity)
	assert.Equal(t, CoverageUnknown, ints.Coverage)
	assert.Nil(t, ints.Earliest)

	sub := detail(t, r, "raw_sub")
	require.Len(t, sub.PartitionList, 1, "the sub-partition's own partitions are not listed under the parent")
	assert.True(t, sub.PartitionList[0].SubPartitioned)
	assert.False(t, sub.PartitionList[0].RowsKnown, "a partitioned partition has no estimate of its own")
	assert.Equal(t, CoverageNextMissing, sub.Coverage)
	assert.Equal(t, CoverageUnknown, detail(t, r, "raw_list").Coverage)

	missing, err := r.Table(context.Background(), "raw_sub_1", fixedNow)
	require.NoError(t, err)
	assert.Nil(t, missing, "a partition is not a parent")
	missing, err = r.Table(context.Background(), "no_such_table; DROP TABLE x", fixedNow)
	require.NoError(t, err)
	assert.Nil(t, missing)
}

func TestPartitionPositionsAndDueToDrop(t *testing.T) {
	pool := testpg.ScratchDB(t, "pinfo_pos")
	monthly(t, pool, "pos_t", "2026-04", "2026-05", "2026-06", "2026-07")
	exec(t, pool, `CREATE TABLE pos_t_default PARTITION OF pos_t DEFAULT`)
	monthly(t, pool, "pos_unmanaged", "2026-06")
	// The manager's record for one of them: 30 days of retention.
	exec(t, pool, `INSERT INTO app_partition_passes (table_name, granularity, retention_days, ahead, tick_seconds, ended_at, ok, error, created, dropped)
		VALUES ('pos_t', 'MONTH', 30, 3, 86400, $1, false, 'boom', 2, 1)`, fixedNow.Add(-time.Hour))
	r := NewReader(pool)

	d := detail(t, r, "pos_t")
	names := make([]string, len(d.PartitionList))
	got := map[string]Partition{}
	for i, p := range d.PartitionList {
		names[i] = p.Name
		got[p.Name] = p
	}
	assert.Equal(t, []string{"pos_t_2026_07", "pos_t_2026_06", "pos_t_2026_05", "pos_t_2026_04", "pos_t_default"}, names, "newest first, DEFAULT last")
	assert.Equal(t, PositionPast, got["pos_t_2026_04"].Position)
	assert.Equal(t, PositionPast, got["pos_t_2026_05"].Position)
	assert.Equal(t, PositionCurrent, got["pos_t_2026_06"].Position)
	assert.Equal(t, PositionFuture, got["pos_t_2026_07"].Position)
	assert.Equal(t, PositionDefault, got["pos_t_default"].Position)

	require.NotNil(t, got["pos_t_2026_04"].DueToDrop)
	assert.Equal(t, time.Date(2026, 5, 31, 0, 0, 0, 0, time.UTC), *got["pos_t_2026_04"].DueToDrop, "upper bound (May 1) plus 30 days")
	assert.Equal(t, time.Date(2026, 7, 31, 0, 0, 0, 0, time.UTC), *got["pos_t_2026_06"].DueToDrop)
	assert.Nil(t, got["pos_t_default"].DueToDrop, "a DEFAULT partition has no upper bound")

	require.NotNil(t, d.Pass)
	assert.Equal(t, PassRecord{
		Granularity: "MONTH", RetentionDays: 30, Ahead: 3, TickSeconds: 86400, EndedAt: fixedNow.Add(-time.Hour),
		OK: false, Error: "boom", Created: 2, Dropped: 1,
	}, *d.Pass)

	un := detail(t, r, "pos_unmanaged")
	assert.Nil(t, un.Pass, "no record for a table the manager does not keep")
	require.Len(t, un.PartitionList, 1)
	assert.Nil(t, un.PartitionList[0].DueToDrop, "no retention is known without a record")
}

func TestRowEstimatesAndSizes(t *testing.T) {
	pool := testpg.ScratchDB(t, "pinfo_rows")
	monthly(t, pool, "rows_t", "2026-06", "2026-07")
	r := NewReader(pool)

	d := detail(t, r, "rows_t")
	assert.False(t, d.RowsKnown, "partitions never analysed have no estimate")

	exec(t, pool, `INSERT INTO rows_t SELECT g, '2026-06-10' FROM generate_series(1, 50) g`)
	exec(t, pool, `ANALYZE rows_t_2026_06`)
	exec(t, pool, `ANALYZE rows_t_2026_07`)
	d = detail(t, r, "rows_t")
	assert.True(t, d.RowsKnown)
	assert.EqualValues(t, 50, d.EstRows)
	assert.Positive(t, d.TotalBytes)
	assert.Equal(t, d.TotalBytes, d.PartitionList[0].TotalBytes+d.PartitionList[1].TotalBytes)
}

func TestUnboundedTimeBoundsAndDetachPending(t *testing.T) {
	pool := testpg.ScratchDB(t, "pinfo_bounds")
	// Time range with MINVALUE and MAXVALUE bounds must be parsed and judged as CoverageOK.
	exec(t, pool, `CREATE TABLE unbounded_t (id int, at timestamptz NOT NULL) PARTITION BY RANGE (at)`)
	exec(t, pool, `CREATE TABLE unbounded_t_early PARTITION OF unbounded_t FOR VALUES FROM (MINVALUE) TO ('2026-06-01 00:00:00+00')`)
	exec(t, pool, `CREATE TABLE unbounded_t_cur PARTITION OF unbounded_t FOR VALUES FROM ('2026-06-01 00:00:00+00') TO (MAXVALUE)`)
	r := NewReader(pool)

	d := detail(t, r, "unbounded_t")
	assert.Equal(t, CoverageOK, d.Coverage)
	require.Len(t, d.PartitionList, 2)
	assert.Equal(t, "unbounded_t_cur", d.PartitionList[0].Name)
	assert.True(t, d.PartitionList[0].ToUnbounded)
	assert.Equal(t, PositionCurrent, d.PartitionList[0].Position)
	assert.Equal(t, "unbounded_t_early", d.PartitionList[1].Name)
	assert.True(t, d.PartitionList[1].FromUnbounded)
	assert.Equal(t, PositionPast, d.PartitionList[1].Position)

	// A DetachPending partition must NOT count toward active coverage.
	cur := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	next := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	det := &TableDetail{
		PartitionList: []Partition{
			{Name: "det_t_2026_06", From: &cur, To: &next, Position: PositionCurrent, DetachPending: true},
			{Name: "det_t_2026_07", From: &next, To: func() *time.Time { x := next.AddDate(0, 1, 0); return &x }(), Position: PositionFuture},
		},
	}
	det.Name, det.Partitions = "det_t", 2
	summarize(det, "r")
	assert.Equal(t, 1, det.DetachPending)
	assert.Equal(t, CoverageCurrentMissing, det.Coverage, "a detach-pending current partition does not accept inserts")
}
