package usage

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
)

// Entry is one usage entry to record: an item of POST /api/usage/batch, or a platform feature's
// own usage (docs/metering-spec.md section 8). Every field is checked by the caller.
type Entry struct {
	ID            string
	ApplicationID string
	ClientID      string
	MeterID       string
	Quantity      int64
	OccurredAt    time.Time
	CorrelationID string
	Reference     string
	// RecordedBy is the principal that delivered the entry.
	RecordedBy string
}

// Ledger writes entries to usage_entries and adds them to usage_counters, and reads the counters.
type Ledger struct {
	pool *pgxpool.Pool
	q    *dbq.Queries
	// GraceDays decides the open period, and so which entries are late.
	GraceDays int
}

// NewLedger wires a ledger.
func NewLedger(pool *pgxpool.Pool, graceDays int) *Ledger {
	return &Ledger{pool: pool, q: dbq.New(pool), GraceDays: graceDays}
}

// Recorded is what Record did with one entry.
type Recorded struct {
	// Accepted is false for a duplicate: the ledger already held (application, id, occurredAt).
	Accepted bool
	// Late: counted in the windows of now, not of its occurredAt.
	Late bool
}

// Record writes entries in tx, in one statement, and adds the accepted ones to their counters:
// each entry counts once, in the hour, day and month of its occurredAt (or of now when late). The
// transaction holds the close lock shared, so a statement never closes while it could still count
// into it. The result is positional.
//
// Every instant is taken at the microsecond, the precision the database keeps: an occurredAt with
// nanoseconds (Linux's clock, an RFC 3339 instant) is matched against the row the insert returns,
// and is the same entry as one that differs from it only below the microsecond.
func (l *Ledger) Record(ctx context.Context, tx pgx.Tx, now time.Time, entries []Entry) ([]Recorded, error) {
	out := make([]Recorded, len(entries))
	if len(entries) == 0 {
		return out, nil
	}
	q := l.q.WithTx(tx)
	if err := q.UsageCloseLockShared(ctx); err != nil {
		return nil, fmt.Errorf("usage close lock: %w", err)
	}
	closedThrough, err := q.UsageClosedThrough(ctx)
	if err != nil {
		return nil, fmt.Errorf("usage closed periods: %w", err)
	}
	now = stored(now)
	p := dbq.UsageEntriesInsertParams{}
	occurred := make([]time.Time, len(entries))
	counted := make([]time.Time, len(entries))
	for i, e := range entries {
		occurred[i] = stored(e.OccurredAt)
		at, late := CountedAt(occurred[i], now, l.GraceDays, closedThrough)
		counted[i], out[i].Late = at, late
		p.ApplicationIds = append(p.ApplicationIds, e.ApplicationID)
		p.Ids = append(p.Ids, e.ID)
		p.OccurredAts = append(p.OccurredAts, occurred[i])
		p.CountedAts = append(p.CountedAts, at)
		p.Lates = append(p.Lates, late)
		p.ClientIds = append(p.ClientIds, e.ClientID)
		p.MeterIds = append(p.MeterIds, e.MeterID)
		p.Quantities = append(p.Quantities, e.Quantity)
		p.CorrelationIds = append(p.CorrelationIds, e.CorrelationID)
		p.Refs = append(p.Refs, e.Reference)
		p.RecordedAts = append(p.RecordedAts, now)
		p.RecordedBys = append(p.RecordedBys, e.RecordedBy)
	}
	rows, err := q.UsageEntriesInsert(ctx, p)
	if err != nil {
		return nil, fmt.Errorf("usage_entries insert: %w", err)
	}
	type key struct {
		app, id string
		at      int64
	}
	inserted := make(map[key]bool, len(rows))
	for _, r := range rows {
		inserted[key{r.ApplicationID, r.ID, r.OccurredAt.UnixNano()}] = true
	}
	sums := map[counterKey]*counterSum{}
	for i, e := range entries {
		k := key{e.ApplicationID, e.ID, occurred[i].UnixNano()}
		if !inserted[k] {
			continue // a duplicate, or the second of two equal items of this request
		}
		delete(inserted, k)
		out[i].Accepted = true
		for _, w := range Windows(counted[i]) {
			ck := counterKey{e.ClientID, e.MeterID, w.Kind, w.Start}
			s := sums[ck]
			if s == nil {
				s = &counterSum{application: e.ApplicationID}
				sums[ck] = s
			}
			s.quantity += e.Quantity
			s.entries++
			if out[i].Late {
				s.lateQuantity += e.Quantity
				s.lateEntries++
			}
		}
	}
	if len(sums) == 0 {
		return out, nil
	}
	keys := make([]counterKey, 0, len(sums))
	for k := range sums {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b counterKey) int {
		return cmp.Or(cmp.Compare(a.client, b.client), cmp.Compare(a.meter, b.meter),
			cmp.Compare(a.kind, b.kind), a.start.Compare(b.start))
	})
	c := dbq.UsageCountersAddParams{}
	for _, k := range keys {
		s := sums[k]
		c.ClientIds = append(c.ClientIds, k.client)
		c.MeterIds = append(c.MeterIds, k.meter)
		c.WindowKinds = append(c.WindowKinds, string(k.kind))
		c.WindowStarts = append(c.WindowStarts, k.start)
		c.ApplicationIds = append(c.ApplicationIds, s.application)
		c.Quantities = append(c.Quantities, s.quantity)
		c.EntryCounts = append(c.EntryCounts, s.entries)
		c.LateQuantities = append(c.LateQuantities, s.lateQuantity)
		c.LateEntryCounts = append(c.LateEntryCounts, s.lateEntries)
	}
	if err := q.UsageCountersAdd(ctx, c); err != nil {
		return nil, fmt.Errorf("usage_counters add: %w", err)
	}
	return out, nil
}

// stored is t as a timestamptz column holds it: UTC, at the microsecond (pgx drops the rest).
func stored(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }

// RecordTx is Record in a transaction of its own.
func (l *Ledger) RecordTx(ctx context.Context, now time.Time, entries []Entry) ([]Recorded, error) {
	var out []Recorded
	err := pgx.BeginTxFunc(ctx, l.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		var err error
		out, err = l.Record(ctx, tx, now, entries)
		return err
	})
	return out, err
}

type counterKey struct {
	client, meter string
	kind          WindowKind
	start         time.Time
}

type counterSum struct {
	application                                  string
	quantity, entries, lateQuantity, lateEntries int64
}

// Usage is what a client used on a meter in the windows that hold one instant.
type Usage map[WindowKind]int64

// Current reads the hour, day and month counters of a client and meter for the windows that hold
// at (zero for a window with no counter).
func (l *Ledger) Current(ctx context.Context, clientID, meterID string, at time.Time) (Usage, error) {
	w := Windows(at)
	rows, err := l.q.UsageCountersCurrent(ctx, dbq.UsageCountersCurrentParams{
		ClientID: clientID, MeterID: meterID, HourStart: w[0].Start, DayStart: w[1].Start, MonthStart: w[2].Start,
	})
	if err != nil {
		return nil, fmt.Errorf("usage_counters current: %w", err)
	}
	u := Usage{WindowHour: 0, WindowDay: 0, WindowMonth: 0}
	for _, r := range rows {
		u[WindowKind(r.WindowKind)] = r.Quantity
	}
	return u, nil
}
