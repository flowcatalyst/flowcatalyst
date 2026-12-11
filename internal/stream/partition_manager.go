package stream

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
)

// PartitionManager maintains the monthly RANGE partitions on the partitioned
// messaging tables. Each pass:
//
//   - ensures monthly partitions exist for the current month + the next
//     MonthsForward months on every partitioned parent;
//   - drops partitions whose entire date range ends before the retention
//     cutoff (now - RetentionDays);
//   - with a file payload store (PayloadStore), removes what it stored before
//     the retention cutoff plus PayloadExpirySlackDays;
//   - prunes msg_event_types_seen of the pairs whose events have all been
//     dropped (pruneEventTypesSeen), and msg_dispatch_job_values_seen of the
//     combinations whose jobs have (pruneDispatchJobValuesSeen).
//
// Partition naming (migrations 019/022): `<parent>_YYYY_MM`. The drop pass
// parses the `YYYY_MM` suffix to compute each partition's age.
//
// Deliberately depends on no Postgres extension (pg_partman/pg_cron) — RDS
// extension allowlists move on AWS's schedule, not ours. Pure-Go maintenance
// gives identical behaviour in dev and prod.
//
// Drop-in safety: every parent is guarded by isPartitioned — if a populated
// upstream DB never applied the partitioning migration, the parent is a plain
// table and is silently skipped (CREATE … PARTITION OF would otherwise error
// on every tick).
type PartitionManager struct {
	pool   *pgxpool.Pool
	Health *Health

	// Config is applied with DefaultPartitionManagerConfig() filling any
	// zero fields at Run time, so the back-compat NewPartitionManager(pool)
	// path keeps working.
	Config PartitionManagerConfig
	// IsLeader gates each pass; nil means always-leader (single instance).
	// The DDL (CREATE/DROP) is idempotent, but gating avoids needless
	// concurrent churn across replicas.
	IsLeader func() bool
	// PayloadStore, when set, is a payload store the platform cleans itself
	// (the file store: payloadstore.Expirer): each pass removes what it
	// stored before the partition cutoff plus PayloadExpirySlackDays
	// (docs/payload-offload-design.md, section 7). Nil for no store and for
	// an S3 store, which a lifecycle rule on its bucket expires: the
	// platform never deletes from S3.
	PayloadStore PayloadExpirer
}

// PayloadExpirer is a payload store whose expired payloads the partition
// manager removes (payloadstore.Expirer, which the file store implements).
type PayloadExpirer interface {
	RemoveExpired(ctx context.Context, cutoff time.Time) (removed int, err error)
}

// PayloadExpirySlackDays is how long a stored payload outlives the retention
// of msg_payloads: a monthly partition keeps a row up to 31 days past the
// retention, so a payload object is kept for the retention plus 35 days
// (payloadstore.ExpirySlackDays, and the S3 lifecycle rule's figure).
const PayloadExpirySlackDays = 35

// PartitionManagerConfig tunes the manager (months forward / retention days /
// tick interval), plus a shorter retention for the scheduled-job history
// tables.
type PartitionManagerConfig struct {
	MonthsForward int           // forward monthly partitions to keep ahead (default 3)
	RetentionDays int           // drop partitions whose range ends before now-this (default 90)
	TickInterval  time.Duration // re-check cadence after the startup pass (default 24h)
	// ScheduledJobRetentionDays applies to the scheduled-job history tables
	// (msg_scheduled_job_instances + msg_scheduled_job_instance_logs) instead
	// of RetentionDays: firing history is operational noise, not the
	// event/dispatch audit trail, so it defaults to a shorter 30 days
	// (owner decision). With monthly partitions the on-disk window floats
	// between retention and retention+1 month, since a partition only drops
	// once its entire range passes the cutoff.
	ScheduledJobRetentionDays int
	// UsageRetentionDays applies to the metering ledger and counters (usage_entries,
	// usage_counters; docs/metering-spec.md section 4.3) instead of RetentionDays: a statement
	// can be checked entry by entry for thirteen months. Their partitions are also created back
	// to the cutoff, because an entry is stored under the month it happened in, which may be
	// before this process first ran.
	UsageRetentionDays int
	// MailRetentionDays applies to the mail record (mail_messages, mail_deliveries;
	// docs/mail-spec.md section 12, FC_MAIL_RETENTION_DAYS) instead of RetentionDays.
	MailRetentionDays int
}

// DefaultPartitionManagerConfig returns the standard defaults (including the
// scheduled-job history retention).
func DefaultPartitionManagerConfig() PartitionManagerConfig {
	return PartitionManagerConfig{
		MonthsForward:             3,
		RetentionDays:             90,
		TickInterval:              24 * time.Hour,
		ScheduledJobRetentionDays: 30,
		UsageRetentionDays:        400,
		MailRetentionDays:         400,
	}
}

// PartitionedTables is the canonical list of partitioned parents
// (migrations 019/020/022, 123 for msg_payloads, 180 for the key tables). The
// key tables msg_event_search_keys and msg_dispatch_job_search_keys keep the global
// RetentionDays, the retention of msg_events_read and msg_dispatch_jobs_read
// whose records they index. msg_payloads keeps the
// global RetentionDays: a payload row is stored under the created_at of the
// event or job that points at it, so it is dropped in the same month as that
// row (docs/payload-offload-design.md, section 7).
var PartitionedTables = []string{
	"msg_events",
	"msg_events_read",
	"msg_dispatch_jobs",
	"msg_dispatch_jobs_read",
	"msg_dispatch_job_attempts",
	"msg_scheduled_job_instances",
	"msg_scheduled_job_instance_logs",
	"msg_payloads",
	"msg_event_search_keys",
	"msg_dispatch_job_search_keys",
	"usage_entries",
	"usage_counters",
	"mail_messages",
	"mail_deliveries",
	"pm_instances",
	"pm_transitions",
	"pm_seen_events",
}

// scheduledJobHistoryTables get ScheduledJobRetentionDays instead of the
// global RetentionDays (see PartitionManagerConfig).
var scheduledJobHistoryTables = map[string]bool{
	"msg_scheduled_job_instances":     true,
	"msg_scheduled_job_instance_logs": true,
}

// usageTables get UsageRetentionDays and their past partitions (see PartitionManagerConfig).
var usageTables = map[string]bool{
	"usage_entries":  true,
	"usage_counters": true,
}

// mailTables get MailRetentionDays (see PartitionManagerConfig).
var mailTables = map[string]bool{
	"mail_messages":   true,
	"mail_deliveries": true,
}

// retentionFor picks the retention window for parent.
func (c PartitionManagerConfig) retentionFor(parent string) int {
	if scheduledJobHistoryTables[parent] {
		return c.ScheduledJobRetentionDays
	}
	if usageTables[parent] {
		return c.UsageRetentionDays
	}
	if mailTables[parent] {
		return c.MailRetentionDays
	}
	return c.RetentionDays
}

// NewPartitionManager wires a manager with default config + always-leader.
func NewPartitionManager(pool *pgxpool.Pool) *PartitionManager {
	return &PartitionManager{pool: pool}
}

func (m *PartitionManager) cfg() PartitionManagerConfig {
	c := m.Config
	d := DefaultPartitionManagerConfig()
	if c.MonthsForward <= 0 {
		c.MonthsForward = d.MonthsForward
	}
	if c.RetentionDays <= 0 {
		c.RetentionDays = d.RetentionDays
	}
	if c.TickInterval <= 0 {
		c.TickInterval = d.TickInterval
	}
	if c.ScheduledJobRetentionDays <= 0 {
		c.ScheduledJobRetentionDays = d.ScheduledJobRetentionDays
	}
	if c.UsageRetentionDays <= 0 {
		c.UsageRetentionDays = d.UsageRetentionDays
	}
	if c.MailRetentionDays <= 0 {
		c.MailRetentionDays = d.MailRetentionDays
	}
	return c
}

func (m *PartitionManager) leader() bool {
	if m.IsLeader == nil {
		return true
	}
	return m.IsLeader()
}

// Run ticks once on startup, then every Config.TickInterval, until ctx is
// cancelled.
func (m *PartitionManager) Run(ctx context.Context) {
	cfg := m.cfg()
	if m.Health != nil {
		m.Health.SetRunning(true)
		defer m.Health.SetRunning(false)
	}
	m.runPass(ctx)

	tick := time.NewTicker(cfg.TickInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			slog.Info("partition manager stopped")
			return
		case <-tick.C:
			m.runPass(ctx)
		}
	}
}

func (m *PartitionManager) runPass(ctx context.Context) {
	if !m.leader() {
		return
	}
	created, dropped, err := m.pass(ctx)
	if err != nil {
		slog.Warn("partition manager pass failed", "err", err)
		if m.Health != nil {
			m.Health.RecordError()
		}
		return
	}
	if m.Health != nil {
		// Count partitions created+dropped this pass; 0 still
		// stamps last-poll on a quiet tick.
		m.Health.AddProcessed(uint64(created + dropped))
	}
	if created > 0 || dropped > 0 {
		slog.Info("partition manager pass", "created", created, "dropped", dropped)
	}
}

// pass runs one full create+drop sweep across all partitioned parents.
func (m *PartitionManager) pass(ctx context.Context) (created, dropped int, err error) {
	cfg := m.cfg()
	now := time.Now().UTC()
	for _, parent := range PartitionedTables {
		ok, perr := m.isPartitioned(ctx, parent)
		if perr != nil {
			return created, dropped, fmt.Errorf("is_partitioned(%s): %w", parent, perr)
		}
		if !ok {
			// Not a partitioned table in this DB (drop-in over a
			// non-partitioned upstream schema) — skip silently.
			continue
		}
		before, serr := m.partitionNames(ctx, parent)
		if serr != nil {
			return created, dropped, fmt.Errorf("list partitions(%s): %w", parent, serr)
		}
		var errs []error
		_, cerr := m.ensureForward(ctx, parent, now, cfg.MonthsForward)
		if cerr != nil {
			slog.Warn("partition manager: ensure forward failed", "parent", parent, "err", cerr)
			errs = append(errs, cerr)
		}
		if usageTables[parent] {
			_, berr := m.ensureBack(ctx, parent, now, cfg.retentionFor(parent))
			if berr != nil {
				slog.Warn("partition manager: ensure back failed", "parent", parent, "err", berr)
				errs = append(errs, berr)
			}
		}
		// Created is what exists now and did not before: a statement that found its
		// partition already there creates nothing.
		c := 0
		if after, aerr := m.partitionNames(ctx, parent); aerr != nil {
			errs = append(errs, fmt.Errorf("list partitions: %w", aerr))
		} else {
			for name := range after {
				if !before[name] {
					c++
				}
			}
		}
		created += c
		d, derr := m.dropOld(ctx, parent, now, cfg.retentionFor(parent))
		if derr != nil {
			slog.Warn("partition manager: drop old failed", "parent", parent, "err", derr)
			errs = append(errs, derr)
		}
		dropped += d
		m.recordPass(ctx, cfg, parent, c, d, errors.Join(errs...))
	}
	m.expirePayloads(ctx, now, cfg.retentionFor("msg_payloads"))
	m.pruneEventTypesSeen(ctx, now, cfg.retentionFor("msg_events_read"))
	m.pruneDispatchJobValuesSeen(ctx, now, cfg.retentionFor("msg_dispatch_jobs_read"))
	return created, dropped, nil
}

// partitionPassGranularity is what the manager creates: monthly partitions.
const partitionPassGranularity = "MONTH"

// recordPass stores the outcome of the pass over parent in app_partition_passes, for the
// Partitions console page. A failure to store it is logged and never fails the pass.
func (m *PartitionManager) recordPass(ctx context.Context, cfg PartitionManagerConfig, parent string, created, dropped int, passErr error) {
	arg := dbq.PartitionPassUpsertParams{
		TableName:     parent,
		Granularity:   partitionPassGranularity,
		RetentionDays: int32(cfg.retentionFor(parent)),
		Ahead:         int32(cfg.MonthsForward),
		TickSeconds:   int32(cfg.TickInterval / time.Second),
		EndedAt:       time.Now().UTC(),
		Ok:            passErr == nil,
		Created:       int32(created),
		Dropped:       int32(dropped),
	}
	if passErr != nil {
		msg := passErr.Error()
		const maxPassErrLen = 2048
		if len(msg) > maxPassErrLen {
			msg = msg[:maxPassErrLen-3] + "..."
		}
		arg.Error = &msg
	}
	if err := dbq.New(m.pool).PartitionPassUpsert(ctx, arg); err != nil {
		slog.Warn("partition manager: recording the pass failed", "parent", parent, "err", err)
	}
}

// partitionNames is the names of parent's partitions in the current schema.
func (m *PartitionManager) partitionNames(ctx context.Context, parent string) (map[string]bool, error) {
	rows, err := m.pool.Query(ctx, `
		SELECT child.relname
		FROM pg_inherits i
		JOIN pg_class parent ON i.inhparent = parent.oid
		JOIN pg_class child ON i.inhrelid = child.oid
		WHERE parent.relname = $1
		  AND parent.relnamespace = current_schema()::regnamespace`, parent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		names[n] = true
	}
	return names, rows.Err()
}

// pruneEventTypesSeen removes the (type, client) pairs of msg_event_types_seen
// (migration 177) whose last event has left with its partition: those last
// seen before the oldest month dropOld keeps of msg_events_read, the month the
// retention cutoff falls in. A pair seen since stays. Nothing is pruned when
// msg_events_read is not partitioned (nothing is ever dropped from it). A
// failure is logged, not returned: the partitions are what the pass is for.
func (m *PartitionManager) pruneEventTypesSeen(ctx context.Context, now time.Time, retentionDays int) {
	ok, err := m.isPartitioned(ctx, "msg_events_read")
	if err != nil || !ok {
		return
	}
	oldestKept := EventTypesSeenFloor(now, retentionDays)
	tag, err := m.pool.Exec(ctx, `DELETE FROM msg_event_types_seen WHERE last_seen_on < $1`, oldestKept)
	if err != nil {
		slog.Warn("partition manager: pruning event types seen failed", "before", oldestKept.Format(time.DateOnly), "err", err)
		return
	}
	if n := tag.RowsAffected(); n > 0 {
		slog.Info("partition manager: pruned event types seen", "pairs", n, "before", oldestKept.Format(time.DateOnly))
	}
}

// pruneDispatchJobValuesSeen removes the combinations of
// msg_dispatch_job_values_seen (migration 182) whose last job has left with its
// partition: those last seen before the oldest month dropOld keeps of
// msg_dispatch_jobs_read (the same floor as EventTypesSeenFloor). A combination
// seen since stays. Nothing is pruned when msg_dispatch_jobs_read is not
// partitioned. A failure is logged, not returned.
func (m *PartitionManager) pruneDispatchJobValuesSeen(ctx context.Context, now time.Time, retentionDays int) {
	ok, err := m.isPartitioned(ctx, "msg_dispatch_jobs_read")
	if err != nil || !ok {
		return
	}
	oldestKept := EventTypesSeenFloor(now, retentionDays)
	tag, err := m.pool.Exec(ctx, `DELETE FROM msg_dispatch_job_values_seen WHERE last_seen_on < $1`, oldestKept)
	if err != nil {
		slog.Warn("partition manager: pruning dispatch job values seen failed", "before", oldestKept.Format(time.DateOnly), "err", err)
		return
	}
	if n := tag.RowsAffected(); n > 0 {
		slog.Info("partition manager: pruned dispatch job values seen", "combinations", n, "before", oldestKept.Format(time.DateOnly))
	}
}

// EventTypesSeenFloor is the first day of the oldest monthly partition the
// drop pass keeps at now: the month the retention cutoff (now - retentionDays)
// falls in. A partition is dropped when its end is on or before the cutoff, so
// every earlier month is gone and this one is not.
func EventTypesSeenFloor(now time.Time, retentionDays int) time.Time {
	cutoff := now.UTC().AddDate(0, 0, -retentionDays)
	return time.Date(cutoff.Year(), cutoff.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// expirePayloads removes the stored payloads of a file payload store older
// than the retention of msg_payloads plus PayloadExpirySlackDays. A failure is
// logged, not returned: the partitions are what the pass is for.
func (m *PartitionManager) expirePayloads(ctx context.Context, now time.Time, retentionDays int) {
	if m.PayloadStore == nil {
		return
	}
	cutoff := now.AddDate(0, 0, -(retentionDays + PayloadExpirySlackDays))
	removed, err := m.PayloadStore.RemoveExpired(ctx, cutoff)
	if err != nil {
		slog.Warn("partition manager: removing expired stored payloads failed", "cutoff", cutoff.Format(time.DateOnly), "removed", removed, "err", err)
		return
	}
	if removed > 0 {
		slog.Info("partition manager: removed expired stored payloads", "date_directories", removed, "cutoff", cutoff.Format(time.DateOnly))
	}
}

// isPartitioned reports whether parent is a partitioned table (relkind 'p') in the current schema.
func (m *PartitionManager) isPartitioned(ctx context.Context, parent string) (bool, error) {
	var relkind string
	err := m.pool.QueryRow(ctx,
		`SELECT relkind::text FROM pg_class WHERE relname = $1 AND relnamespace = current_schema()::regnamespace`, parent).Scan(&relkind)
	if err != nil {
		// Not found → not partitioned (table may not exist in this DB).
		if strings.Contains(err.Error(), "no rows") {
			return false, nil
		}
		return false, err
	}
	return relkind == "p", nil
}

// ensureForward creates the current + next MonthsForward monthly partitions.
// Uses CREATE TABLE IF NOT EXISTS … PARTITION OF (valid since PG 10), so it
// is idempotent without a pre-check. The count is of statements run, not of
// partitions that were new; pass counts those.
func (m *PartitionManager) ensureForward(ctx context.Context, parent string, now time.Time, monthsForward int) (int, error) {
	created := 0
	for offset := 0; offset <= monthsForward; offset++ {
		start := monthStart(now, offset)
		end := monthStart(now, offset+1)
		name := fmt.Sprintf("%s_%s", parent, start.Format("2006_01"))
		_, err := m.pool.Exec(ctx, fmt.Sprintf(
			`CREATE TABLE IF NOT EXISTS %s PARTITION OF %s FOR VALUES FROM ('%s') TO ('%s')`,
			pgQuoteIdent(name), pgQuoteIdent(parent),
			start.Format("2006-01-02"), end.Format("2006-01-02")))
		if err != nil {
			return created, fmt.Errorf("create partition %s: %w", name, err)
		}
		created++
	}
	return created, nil
}

// ensureBack creates the monthly partitions of parent from the month that holds the retention
// cutoff (now - retentionDays) to the month before now: exactly the months dropOld keeps. Each is
// CREATE TABLE IF NOT EXISTS, so a pass that finds them all creates nothing new. The count is of
// statements run; pass counts the partitions that are new.
func (m *PartitionManager) ensureBack(ctx context.Context, parent string, now time.Time, retentionDays int) (int, error) {
	cutoff := now.AddDate(0, 0, -retentionDays)
	created := 0
	for start := monthStart(cutoff, 0); start.Before(monthStart(now, 0)); start = start.AddDate(0, 1, 0) {
		end := start.AddDate(0, 1, 0)
		if !end.After(cutoff) {
			continue // dropOld would drop it
		}
		name := fmt.Sprintf("%s_%s", parent, start.Format("2006_01"))
		_, err := m.pool.Exec(ctx, fmt.Sprintf(
			`CREATE TABLE IF NOT EXISTS %s PARTITION OF %s FOR VALUES FROM ('%s') TO ('%s')`,
			pgQuoteIdent(name), pgQuoteIdent(parent),
			start.Format("2006-01-02"), end.Format("2006-01-02")))
		if err != nil {
			return created, fmt.Errorf("create partition %s: %w", name, err)
		}
		created++
	}
	return created, nil
}

// dropOld drops partitions of parent whose entire range ends on or before the
// retention cutoff (now - retentionDays).
func (m *PartitionManager) dropOld(ctx context.Context, parent string, now time.Time, retentionDays int) (int, error) {
	cutoff := now.AddDate(0, 0, -retentionDays)
	rows, err := m.pool.Query(ctx, `
		SELECT child.relname
		FROM pg_inherits i
		JOIN pg_class parent ON i.inhparent = parent.oid
		JOIN pg_class child ON i.inhrelid = child.oid
		WHERE parent.relname = $1
		  AND parent.relnamespace = current_schema()::regnamespace`, parent)
	if err != nil {
		return 0, err
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return 0, err
		}
		names = append(names, n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	dropped := 0
	var dropErrs []error
	for _, name := range names {
		end, ok := parsePartitionEnd(name, parent)
		if !ok {
			continue // not a YYYY_MM monthly partition (e.g. a default) — leave it
		}
		if !end.After(cutoff) { // end <= cutoff
			if _, err := m.pool.Exec(ctx, fmt.Sprintf(`DROP TABLE IF EXISTS %s`, pgQuoteIdent(name))); err != nil {
				slog.Warn("partition manager: drop failed", "partition", name, "err", err)
				dropErrs = append(dropErrs, fmt.Errorf("drop partition %s: %w", name, err))
				continue
			}
			slog.Info("dropped expired partition", "partition", name)
			dropped++
		}
	}
	return dropped, errors.Join(dropErrs...)
}

// monthStart returns the first instant of the month `offset` months from now.
func monthStart(now time.Time, offset int) time.Time {
	return time.Date(now.Year(), now.Month()+time.Month(offset), 1, 0, 0, 0, 0, time.UTC)
}

// parsePartitionEnd extracts the exclusive end (start of the following month)
// from a `<parent>_YYYY_MM` partition name. Returns ok=false for names that
// don't match the monthly convention.
func parsePartitionEnd(name, parent string) (time.Time, bool) {
	suffix := strings.TrimPrefix(name, parent+"_")
	if suffix == name {
		return time.Time{}, false
	}
	parts := strings.Split(suffix, "_")
	if len(parts) != 2 {
		return time.Time{}, false
	}
	year, err1 := strconv.Atoi(parts[0])
	month, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || month < 1 || month > 12 {
		return time.Time{}, false
	}
	start := time.Date(year, time.Month(month), 1, 0, 0, 0, 0, time.UTC)
	return start.AddDate(0, 1, 0), true // exclusive end = first of next month
}

// pgQuoteIdent double-quotes a Postgres identifier (the partition/parent names
// are internal constants + derived suffixes, but quote them defensively).
func pgQuoteIdent(ident string) string {
	return `"` + strings.ReplaceAll(ident, `"`, `""`) + `"`
}
