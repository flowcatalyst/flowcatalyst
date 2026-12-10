// Package partitioninfo reads, from the Postgres catalog, every partitioned table of the
// platform's schema: how it is partitioned, which partitions it has, what they cost, and whether
// the current and the next period can take an insert. It backs the Partitions console page.
//
// Everything here is a read of the catalog (plus the manager's small record of its last pass,
// app_partition_passes). Nothing writes, nothing runs DDL, and no table is scanned: row counts
// are the planner's estimates, which Postgres keeps per relation.
package partitioninfo

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
)

// Coverage says whether a table can take an insert now and when its current period ends.
type Coverage string

const (
	// CoverageOK: the current period and the one after it have a partition, or a DEFAULT
	// partition takes whatever has none.
	CoverageOK Coverage = "OK"
	// CoverageNextMissing: the current period is covered but the one after it is not, so inserts
	// will fail when the current period ends.
	CoverageNextMissing Coverage = "NEXT_MISSING"
	// CoverageCurrentMissing: no partition holds the present time and there is no DEFAULT
	// partition, so inserts fail now.
	CoverageCurrentMissing Coverage = "CURRENT_MISSING"
	// CoverageUnknown: the table is not partitioned by a range the reader understands (list or
	// hash partitioning, or range bounds that are not timestamps), so there is no period to cover.
	CoverageUnknown Coverage = "UNKNOWN"
)

// Granularity is the width of a table's range partitions, inferred from the partitions.
type Granularity string

const (
	GranularityDay     Granularity = "DAY"
	GranularityMonth   Granularity = "MONTH"
	GranularityQuarter Granularity = "QUARTER"
	GranularityYear    Granularity = "YEAR"
	// GranularityOther: every partition has the same width, which is none of the above.
	GranularityOther Granularity = "OTHER"
	// GranularityMixed: the partitions have different widths.
	GranularityMixed Granularity = "MIXED"
	// GranularityUnknown: no partition has a range the reader understands.
	GranularityUnknown Granularity = "UNKNOWN"
)

// Position is where a partition sits relative to the time the reader was asked about.
type Position string

const (
	PositionPast    Position = "PAST"
	PositionCurrent Position = "CURRENT"
	PositionFuture  Position = "FUTURE"
	PositionDefault Position = "DEFAULT"
	// PositionUnknown: the partition's bound is not a timestamp range.
	PositionUnknown Position = "UNKNOWN"
)

// PassRecord is what the stream partition manager recorded about its last pass over a table.
type PassRecord struct {
	Granularity   string
	RetentionDays int
	Ahead         int
	TickSeconds   int
	EndedAt       time.Time
	OK            bool
	Error         string
	Created       int
	Dropped       int
}

// Table is the summary of one partitioned parent table.
type Table struct {
	Name string
	// KeyDef is the partition key as Postgres prints it, e.g. "RANGE (created_at)".
	KeyDef      string
	Granularity Granularity
	HasDefault  bool
	Partitions  int
	// Earliest and Latest are the lowest lower bound and the highest upper bound among the
	// range partitions with a known range; nil when there is none.
	Earliest, Latest *time.Time
	// EstRows sums the planner's row estimates of the partitions. RowsKnown is false when any
	// partition was never analysed (its estimate is unknown), in which case EstRows is only the
	// sum of the ones that are.
	EstRows    int64
	RowsKnown  bool
	TotalBytes int64
	Coverage   Coverage
	// IndexProblems counts the partitioned indexes that are invalid or not attached on every
	// partition, plus the partitions' own indexes that are invalid, not ready or unattached.
	IndexProblems int
	// DetachPending counts partitions stuck in DETACH PARTITION CONCURRENTLY (inhdetachpending);
	// Postgres does not route inserts to them.
	DetachPending int
	// Pass is the manager's record for this table; nil when the stream manager does not keep it.
	Pass *PassRecord
}

// Partition is one partition of a table.
type Partition struct {
	Name string
	// RawBound is the bound as Postgres prints it ("FOR VALUES FROM ... TO ..." or "DEFAULT").
	RawBound string
	// From and To are the range, UTC; nil when the bound is unbounded (MINVALUE/MAXVALUE) or not a
	// timestamp range.
	From, To                   *time.Time
	FromUnbounded, ToUnbounded bool
	Position                   Position
	// EstRows is the planner's estimate; RowsKnown is false when it was never analysed.
	EstRows   int64
	RowsKnown bool
	// HeapBytes is pg_table_size (heap + TOAST + FSM + VM); IndexBytes is pg_indexes_size;
	// TotalBytes is HeapBytes + IndexBytes.
	HeapBytes, IndexBytes, TotalBytes int64
	DetachPending                     bool
	SubPartitioned                    bool
	// DueToDrop is when the manager drops the partition: its upper bound plus the retention of
	// the manager's record. Nil without a record or without a known upper bound.
	DueToDrop *time.Time
}

// Index is a partitioned index of a parent table.
type Index struct {
	Name  string
	Valid bool
	// Attached is how many partitions have an index attached to this one; Partitions is how many
	// partitions the table has.
	Attached, Partitions int
}

// OK reports whether the index is valid and attached on every partition.
func (i Index) OK() bool { return i.Valid && i.Attached >= i.Partitions }

// ChildIndexProblem is an index of a partition that is invalid, not ready, or not attached to
// an index of the parent.
type ChildIndexProblem struct {
	Partition, Index string
	Valid, Ready     bool
	Attached         bool
}

// TableDetail is a Table with its partitions and indexes.
type TableDetail struct {
	Table
	// PartitionList is ordered newest first by lower bound; the partitions with no known range
	// follow, then the DEFAULT partition.
	PartitionList []Partition
	Indexes       []Index
	ChildProblems []ChildIndexProblem
}

// Reader reads the catalog of the pool's current schema.
type Reader struct {
	pool *pgxpool.Pool
}

// NewReader returns a Reader over pool.
func NewReader(pool *pgxpool.Pool) *Reader { return &Reader{pool: pool} }

// Tables lists every partitioned parent of the schema, by name, judged against now.
func (r *Reader) Tables(ctx context.Context, now time.Time) ([]Table, error) {
	all, err := r.load(ctx, now, "")
	if err != nil {
		return nil, err
	}
	out := make([]Table, len(all))
	for i := range all {
		out[i] = all[i].Table
	}
	return out, nil
}

// AllDetails returns every partitioned parent of the schema with its partitions and indexes in a
// single consistent catalog transaction.
func (r *Reader) AllDetails(ctx context.Context, now time.Time) ([]TableDetail, error) {
	return r.load(ctx, now, "")
}

// Table returns the detail of the named parent, or nil, nil when the schema has no partitioned
// parent of that name. The name is bound as a query parameter (never interpolated into SQL).
func (r *Reader) Table(ctx context.Context, name string, now time.Time) (*TableDetail, error) {
	if name == "" {
		return nil, nil
	}
	all, err := r.load(ctx, now, name)
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].Name == name {
			return &all[i], nil
		}
	}
	return nil, nil
}

// load reads the catalog picture in one transaction: a consistent snapshot, in UTC with ISO date
// formatting so bounds print identically whatever the session's settings. When onlyTable is
// non-empty, only that parent table and its partitions/indexes are read.
func (r *Reader) load(ctx context.Context, now time.Time, onlyTable string) ([]TableDetail, error) {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, fmt.Errorf("partitioninfo: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Sizes take AccessShareLock on each relation until transaction end; a partition being dropped
	// must not hold the page for long.
	if _, err := tx.Exec(ctx, `SET LOCAL TimeZone = 'UTC'`); err != nil {
		return nil, fmt.Errorf("partitioninfo: set time zone: %w", err)
	}
	if _, err := tx.Exec(ctx, `SET LOCAL DateStyle = 'ISO, YMD'`); err != nil {
		return nil, fmt.Errorf("partitioninfo: set date style: %w", err)
	}
	if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '3s'`); err != nil {
		return nil, fmt.Errorf("partitioninfo: set lock timeout: %w", err)
	}
	if _, err := tx.Exec(ctx, `SET LOCAL statement_timeout = '20s'`); err != nil {
		return nil, fmt.Errorf("partitioninfo: set statement timeout: %w", err)
	}

	parents, err := readParents(ctx, tx, onlyTable)
	if err != nil {
		return nil, err
	}
	if len(parents) == 0 {
		if err := tx.Commit(ctx); err != nil {
			return nil, fmt.Errorf("partitioninfo: commit: %w", err)
		}
		return nil, nil
	}
	parts, err := readPartitions(ctx, tx, onlyTable)
	if err != nil {
		return nil, err
	}
	idx, err := readIndexes(ctx, tx, onlyTable)
	if err != nil {
		return nil, err
	}
	child, err := readChildProblems(ctx, tx, onlyTable)
	if err != nil {
		return nil, err
	}
	passes, err := dbq.New(tx).PartitionPassFindAll(ctx)
	if err != nil {
		return nil, fmt.Errorf("partitioninfo: read passes: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("partitioninfo: commit: %w", err)
	}

	passOf := map[string]*PassRecord{}
	for _, p := range passes {
		rec := PassRecord{
			Granularity: p.Granularity, RetentionDays: int(p.RetentionDays), Ahead: int(p.Ahead), TickSeconds: int(p.TickSeconds),
			EndedAt: p.EndedAt.UTC(), OK: p.Ok, Created: int(p.Created), Dropped: int(p.Dropped),
		}
		if p.Error != nil {
			rec.Error = *p.Error
		}
		passOf[p.TableName] = &rec
	}

	out := make([]TableDetail, 0, len(parents))
	for _, p := range parents {
		var d TableDetail
		d.Name, d.KeyDef, d.HasDefault, d.Pass = p.name, p.keyDef, p.hasDefault, passOf[p.name]
		d.PartitionList = parts[p.name]
		d.Partitions = len(d.PartitionList)
		for i := range d.PartitionList {
			finishPartition(&d.PartitionList[i], now, d.Pass)
		}
		d.Indexes = idx[p.name]
		for i := range d.Indexes {
			d.Indexes[i].Partitions = d.Partitions
		}
		d.ChildProblems = child[p.name]
		summarize(&d, p.strategy)
		sortPartitions(d.PartitionList)
		out = append(out, d)
	}
	return out, nil
}

type parent struct {
	name, keyDef, strategy string
	hasDefault             bool
}

func readParents(ctx context.Context, tx pgx.Tx, onlyTable string) ([]parent, error) {
	rows, err := tx.Query(ctx, `
		SELECT c.relname, COALESCE(pg_get_partkeydef(c.oid), ''), pt.partstrat::text, pt.partdefid <> 0
		  FROM pg_partitioned_table pt JOIN pg_class c ON c.oid = pt.partrelid
		 WHERE c.relnamespace = current_schema()::regnamespace AND NOT c.relispartition
		   AND ($1 = '' OR c.relname = $1)
		 ORDER BY c.relname`, onlyTable)
	if err != nil {
		return nil, fmt.Errorf("partitioninfo: read parents: %w", err)
	}
	defer rows.Close()
	var out []parent
	for rows.Next() {
		var p parent
		if err := rows.Scan(&p.name, &p.keyDef, &p.strategy, &p.hasDefault); err != nil {
			return nil, fmt.Errorf("partitioninfo: scan parents: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func readPartitions(ctx context.Context, tx pgx.Tx, onlyTable string) (map[string][]Partition, error) {
	rows, err := tx.Query(ctx, `
		SELECT p.relname, c.relname, pg_get_expr(c.relpartbound, c.oid), i.inhdetachpending, c.relkind = 'p',
		       c.reltuples::bigint, COALESCE(pg_table_size(c.oid), 0), COALESCE(pg_indexes_size(c.oid), 0)
		  FROM pg_inherits i
		  JOIN pg_class p ON p.oid = i.inhparent AND p.relkind = 'p' AND NOT p.relispartition
		  JOIN pg_class c ON c.oid = i.inhrelid
		 WHERE p.relnamespace = current_schema()::regnamespace
		   AND ($1 = '' OR p.relname = $1)
		 ORDER BY p.relname, c.relname`, onlyTable)
	if err != nil {
		return nil, fmt.Errorf("partitioninfo: read partitions: %w", err)
	}
	defer rows.Close()
	out := map[string][]Partition{}
	for rows.Next() {
		var parentName string
		var p Partition
		var bound *string
		var est int64
		if err := rows.Scan(&parentName, &p.Name, &bound, &p.DetachPending, &p.SubPartitioned, &est, &p.HeapBytes, &p.IndexBytes); err != nil {
			return nil, fmt.Errorf("partitioninfo: scan partitions: %w", err)
		}
		p.TotalBytes = p.HeapBytes + p.IndexBytes
		if bound != nil {
			p.RawBound = *bound
		}
		// reltuples is -1 until the relation is first analysed or vacuumed.
		p.RowsKnown = est >= 0
		if p.RowsKnown {
			p.EstRows = est
		}
		out[parentName] = append(out[parentName], p)
	}
	return out, rows.Err()
}

func readIndexes(ctx context.Context, tx pgx.Tx, onlyTable string) (map[string][]Index, error) {
	rows, err := tx.Query(ctx, `
		SELECT t.relname, ic.relname, ix.indisvalid,
		       (SELECT count(*) FROM pg_inherits ii WHERE ii.inhparent = ix.indexrelid)
		  FROM pg_index ix
		  JOIN pg_class ic ON ic.oid = ix.indexrelid AND ic.relkind = 'I'
		  JOIN pg_class t ON t.oid = ix.indrelid AND t.relkind = 'p' AND NOT t.relispartition
		 WHERE t.relnamespace = current_schema()::regnamespace
		   AND ($1 = '' OR t.relname = $1)
		 ORDER BY t.relname, ic.relname`, onlyTable)
	if err != nil {
		return nil, fmt.Errorf("partitioninfo: read indexes: %w", err)
	}
	defer rows.Close()
	out := map[string][]Index{}
	for rows.Next() {
		var table string
		var i Index
		if err := rows.Scan(&table, &i.Name, &i.Valid, &i.Attached); err != nil {
			return nil, fmt.Errorf("partitioninfo: scan indexes: %w", err)
		}
		out[table] = append(out[table], i)
	}
	return out, rows.Err()
}

// readChildProblems returns the unhealthy indexes of partitions, keyed by the partition's parent.
func readChildProblems(ctx context.Context, tx pgx.Tx, onlyTable string) (map[string][]ChildIndexProblem, error) {
	rows, err := tx.Query(ctx, `
		SELECT pp.relname, t.relname, ic.relname, ix.indisvalid, ix.indisready,
		       EXISTS (SELECT 1 FROM pg_inherits ii WHERE ii.inhrelid = ix.indexrelid)
		  FROM pg_index ix
		  JOIN pg_class ic ON ic.oid = ix.indexrelid
		  JOIN pg_class t ON t.oid = ix.indrelid AND t.relispartition
		  JOIN pg_inherits ti ON ti.inhrelid = t.oid
		  JOIN pg_class pp ON pp.oid = ti.inhparent AND NOT pp.relispartition
		 WHERE pp.relnamespace = current_schema()::regnamespace
		   AND ($1 = '' OR pp.relname = $1)
		   AND (NOT ix.indisvalid OR NOT ix.indisready
		        OR NOT EXISTS (SELECT 1 FROM pg_inherits ii WHERE ii.inhrelid = ix.indexrelid))
		 ORDER BY pp.relname, t.relname, ic.relname`, onlyTable)
	if err != nil {
		return nil, fmt.Errorf("partitioninfo: read child indexes: %w", err)
	}
	defer rows.Close()
	out := map[string][]ChildIndexProblem{}
	for rows.Next() {
		var parentName string
		var c ChildIndexProblem
		if err := rows.Scan(&parentName, &c.Partition, &c.Index, &c.Valid, &c.Ready, &c.Attached); err != nil {
			return nil, fmt.Errorf("partitioninfo: scan child indexes: %w", err)
		}
		out[parentName] = append(out[parentName], c)
	}
	return out, rows.Err()
}

var (
	// rangeBound matches FOR VALUES FROM ('a'|MINVALUE) TO ('b'|MAXVALUE).
	rangeBound = regexp.MustCompile(`^FOR VALUES FROM \((?:'([^']*)'|(MINVALUE))\) TO \((?:'([^']*)'|(MAXVALUE))\)$`)
	timeLayout = []string{"2006-01-02 15:04:05.999999999-07", "2006-01-02 15:04:05.999999999-07:00", "2006-01-02 15:04:05.999999999", "2006-01-02"}
)

type parsedRange struct {
	from, to                   *time.Time
	fromUnbounded, toUnbounded bool
}

// parseBound reads a range partition's bound text. ok is false for a bound that is not a timestamp
// or date range (with optional MINVALUE/MAXVALUE on one end): a list or hash bound, an integer
// range, both sides unbounded, or several columns. The caller keeps the raw text.
func parseBound(raw string) (parsedRange, bool) {
	m := rangeBound.FindStringSubmatch(strings.TrimSpace(raw))
	if m == nil {
		return parsedRange{}, false
	}
	var out parsedRange
	if m[2] == "MINVALUE" {
		out.fromUnbounded = true
	} else {
		t, ok := parseTime(m[1])
		if !ok {
			return parsedRange{}, false
		}
		out.from = &t
	}
	if m[4] == "MAXVALUE" {
		out.toUnbounded = true
	} else {
		t, ok := parseTime(m[3])
		if !ok {
			return parsedRange{}, false
		}
		out.to = &t
	}
	if out.fromUnbounded && out.toUnbounded {
		return parsedRange{}, false
	}
	return out, true
}

func parseTime(s string) (time.Time, bool) {
	for _, layout := range timeLayout {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

// finishPartition parses the bound and places the partition relative to now.
func finishPartition(p *Partition, now time.Time, pass *PassRecord) {
	if p.RawBound == "DEFAULT" {
		p.Position = PositionDefault
		return
	}
	r, ok := parseBound(p.RawBound)
	if !ok {
		p.Position = PositionUnknown
		return
	}
	p.From, p.To = r.from, r.to
	p.FromUnbounded, p.ToUnbounded = r.fromUnbounded, r.toUnbounded
	switch {
	case p.To != nil && !now.Before(*p.To):
		p.Position = PositionPast
	case p.From == nil || !now.Before(*p.From):
		p.Position = PositionCurrent
	default:
		p.Position = PositionFuture
	}
	if pass != nil && p.To != nil {
		due := p.To.AddDate(0, 0, pass.RetentionDays)
		p.DueToDrop = &due
	}
}

// widthOf names the width of a range. It compares hours with an hour of slack either way: a table
// whose partitions were created in a session time zone other than UTC has bounds that are not
// midnight UTC, and a daylight-saving change lengthens or shortens a day by an hour.
func widthOf(from, to time.Time) Granularity {
	h := to.Sub(from).Hours()
	within := func(days ...float64) bool { return h >= days[0]*24-1 && h <= days[len(days)-1]*24+1 }
	switch {
	case within(1):
		return GranularityDay
	case within(28, 31):
		return GranularityMonth
	case within(89, 92):
		return GranularityQuarter
	case within(365, 366):
		return GranularityYear
	}
	return GranularityOther
}

// summarize fills the table-level fields of d from its partitions.
func summarize(d *TableDetail, strategy string) {
	d.RowsKnown = true
	var ranges []Partition
	d.Granularity = GranularityUnknown
	boundedWidths := 0
	for _, p := range d.PartitionList {
		d.TotalBytes += p.TotalBytes
		d.EstRows += p.EstRows
		if !p.RowsKnown {
			d.RowsKnown = false
		}
		if p.DetachPending {
			// Postgres excludes inhdetachpending partitions from tuple routing; they do not cover
			// inserts.
			d.DetachPending++
			continue
		}
		if p.From == nil && p.To == nil {
			continue
		}
		ranges = append(ranges, p)
		if p.From != nil && p.To != nil {
			w := widthOf(*p.From, *p.To)
			boundedWidths++
			if boundedWidths == 1 {
				d.Granularity = w
			} else if d.Granularity != w {
				d.Granularity = GranularityMixed
			}
		}
		if p.From != nil && (d.Earliest == nil || p.From.Before(*d.Earliest)) {
			d.Earliest = p.From
		}
		if p.To != nil && (d.Latest == nil || p.To.After(*d.Latest)) {
			d.Latest = p.To
		}
	}
	for _, i := range d.Indexes {
		if !i.OK() {
			d.IndexProblems++
		}
	}
	d.IndexProblems += len(d.ChildProblems)
	d.Coverage = coverage(d, ranges, strategy)
}

// coverage judges whether an insert at now, and one in the period after the current one, finds a
// partition. now is implied by the positions the partitions already carry.
func coverage(d *TableDetail, ranges []Partition, strategy string) Coverage {
	// Only a range partitioned table has periods to cover; and when active non-default partitions
	// exist but none has a timestamp range, the key is not time and there is nothing to judge.
	if strategy != "r" || (len(ranges) == 0 && d.hasActiveUnknownRange()) {
		return CoverageUnknown
	}
	activeDefault := d.hasActiveDefault()
	var current *Partition
	for i := range ranges {
		if ranges[i].Position == PositionCurrent {
			current = &ranges[i]
			break
		}
	}
	if current == nil {
		if activeDefault {
			return CoverageOK
		}
		return CoverageCurrentMissing
	}
	// An unbounded upper bound (MAXVALUE) covers every future period.
	if current.To == nil {
		return CoverageOK
	}
	// The next period starts where the current one ends: covered when some partition holds that instant.
	for _, p := range ranges {
		if (p.From == nil || !p.From.After(*current.To)) && (p.To == nil || current.To.Before(*p.To)) {
			return CoverageOK
		}
	}
	if activeDefault {
		return CoverageOK
	}
	return CoverageNextMissing
}

func (d *TableDetail) hasActiveDefault() bool {
	if !d.HasDefault {
		return false
	}
	for _, p := range d.PartitionList {
		if p.Position == PositionDefault && !p.DetachPending {
			return true
		}
	}
	return false
}

func (d *TableDetail) hasActiveUnknownRange() bool {
	for _, p := range d.PartitionList {
		if !p.DetachPending && p.Position == PositionUnknown {
			return true
		}
	}
	return false
}

// sortPartitions orders newest lower bound first, then unbounded-lower/MAXVALUE ranges, then
// partitions with no known range by name, then the DEFAULT partition.
func sortPartitions(ps []Partition) {
	rank := func(p Partition) int {
		switch {
		case p.Position == PositionDefault:
			return 2
		case p.From == nil && p.To == nil:
			return 1
		}
		return 0
	}
	slices.SortStableFunc(ps, func(a, b Partition) int {
		if c := cmp.Compare(rank(a), rank(b)); c != 0 {
			return c
		}
		if a.From != nil && b.From != nil {
			if c := b.From.Compare(*a.From); c != 0 {
				return c
			}
		} else if a.From != nil || b.From != nil {
			// Concrete lower bound sorts newer than MINVALUE.
			if a.From != nil {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Name, b.Name)
	})
}
