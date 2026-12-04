//go:build integration

package usage

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
)

func TestMain(m *testing.M) { testpg.RunMain(m) }

func counter(t *testing.T, l *Ledger, client, meter string, kind WindowKind, start time.Time) (q, n, lq, ln int64) {
	t.Helper()
	err := l.pool.QueryRow(context.Background(), `
		SELECT quantity, entries, late_quantity, late_entries FROM usage_counters
		 WHERE client_id = $1 AND meter_id = $2 AND window_kind = $3 AND window_start = $4`,
		client, meter, string(kind), start).Scan(&q, &n, &lq, &ln)
	if err != nil {
		return 0, 0, 0, 0
	}
	return q, n, lq, ln
}

// An entry counts once, in the windows of its occurredAt; a late one in the windows of its
// arrival, marked; a duplicate (same application, id and instant) adds nothing, in the same
// request or a later one.
func TestLedgerCountsOnceInTheRightWindows(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	_, err := pool.Exec(ctx, `DELETE FROM usage_entries WHERE client_id = 'clt_ledger1'; DELETE FROM usage_counters WHERE client_id = 'clt_ledger1'`)
	require.NoError(t, err)
	l := NewLedger(pool, 3)
	now := time.Now().UTC().Truncate(time.Second)
	earlier := now.Add(-2 * time.Hour)
	e := func(id string, qty int64, at time.Time) Entry {
		return Entry{
			ID: id, ApplicationID: "app_ledger1", ClientID: "clt_ledger1", MeterID: "mtr_ledger1",
			Quantity: qty, OccurredAt: at, CorrelationID: "c", RecordedBy: "prn_x",
		}
	}
	got, err := l.RecordTx(ctx, now, []Entry{e("a", 5, earlier), e("b", 7, now), e("a", 5, earlier), e("f", 11, now.Add(time.Hour))})
	require.NoError(t, err)
	assert.Equal(t, []Recorded{{Accepted: true}, {Accepted: true}, {Accepted: false}, {Accepted: true, Late: true}}, got)

	// delivered again: nothing added
	got, err = l.RecordTx(ctx, now, []Entry{e("a", 5, earlier), e("b", 7, now)})
	require.NoError(t, err)
	assert.Equal(t, []Recorded{{}, {}}, got)

	month := MonthStart(now)
	q, n, lq, ln := counter(t, l, "clt_ledger1", "mtr_ledger1", WindowMonth, month)
	if !MonthStart(earlier).Equal(month) {
		t.Skip("the test ran across a month boundary")
	}
	assert.Equal(t, [4]int64{23, 3, 11, 1}, [4]int64{q, n, lq, ln}, "month: 5 + 7 + 11 (late)")
	q, n, _, _ = counter(t, l, "clt_ledger1", "mtr_ledger1", WindowHour, earlier.Truncate(time.Hour))
	assert.Equal(t, [2]int64{5, 1}, [2]int64{q, n}, "the hour it happened in, not of its arrival")
	q, _, lq, _ = counter(t, l, "clt_ledger1", "mtr_ledger1", WindowHour, now.Truncate(time.Hour))
	assert.Equal(t, [2]int64{18, 11}, [2]int64{q, lq}, "the late entry counts in the hour of its arrival")

	cur, err := l.Current(ctx, "clt_ledger1", "mtr_ledger1", now)
	require.NoError(t, err)
	assert.Equal(t, int64(23), cur[WindowMonth])
	assert.Equal(t, int64(18), cur[WindowHour])

	var late bool
	var counted time.Time
	require.NoError(t, pool.QueryRow(ctx, `SELECT late, counted_at FROM usage_entries WHERE application_id = 'app_ledger1' AND id = 'f'`).Scan(&late, &counted))
	assert.True(t, late)
	assert.True(t, counted.Equal(now))
}

// An occurredAt finer than the database keeps (a microsecond) counts like any other: Linux's clock
// and an RFC 3339 instant with nanoseconds give one. The stored instant is the microsecond, so a
// repeat that differs only below it is the same entry, a duplicate.
func TestLedgerCountsAnInstantWithNanoseconds(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	_, err := pool.Exec(ctx, `DELETE FROM usage_entries WHERE client_id = 'clt_ledger2'; DELETE FROM usage_counters WHERE client_id = 'clt_ledger2'`)
	require.NoError(t, err)
	l := NewLedger(pool, 3)
	now := time.Now().UTC().Truncate(time.Second).Add(123_456_789 * time.Nanosecond)
	e := func(at time.Time) Entry {
		return Entry{
			ID: "n", ApplicationID: "app_ledger2", ClientID: "clt_ledger2", MeterID: "mtr_ledger2",
			Quantity: 4, OccurredAt: at, CorrelationID: "c", RecordedBy: "prn_x",
		}
	}
	got, err := l.RecordTx(ctx, now, []Entry{e(now)})
	require.NoError(t, err)
	assert.Equal(t, []Recorded{{Accepted: true}}, got)

	got, err = l.RecordTx(ctx, now, []Entry{e(now.Add(1 * time.Nanosecond))})
	require.NoError(t, err)
	assert.Equal(t, []Recorded{{Accepted: false}}, got, "the same microsecond is the same entry")

	for _, w := range Windows(now) {
		q, n, _, _ := counter(t, l, "clt_ledger2", "mtr_ledger2", w.Kind, w.Start)
		assert.Equal(t, [2]int64{4, 1}, [2]int64{q, n}, "the %s counter", w.Kind)
	}
	var occurred time.Time
	require.NoError(t, pool.QueryRow(ctx, `SELECT occurred_at FROM usage_entries WHERE application_id = 'app_ledger2' AND id = 'n'`).Scan(&occurred))
	assert.True(t, occurred.Equal(now.Truncate(time.Microsecond)))
}
