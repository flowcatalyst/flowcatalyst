//go:build integration

package stream

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
)

type seenRow struct {
	Type, Client string
	Day          string
	// Version is the row's xmin and xmax: unchanged when the row was neither
	// rewritten nor locked.
	Version string
}

func typesSeen(t *testing.T, pool *pgxpool.Pool) []seenRow {
	t.Helper()
	rows, err := pool.Query(context.Background(),
		`SELECT type, client_id, last_seen_on::text, xmin::text || '/' || xmax::text
		   FROM msg_event_types_seen ORDER BY type, client_id`)
	require.NoError(t, err)
	defer rows.Close()
	var out []seenRow
	for rows.Next() {
		var r seenRow
		require.NoError(t, rows.Scan(&r.Type, &r.Client, &r.Day, &r.Version))
		out = append(out, r)
	}
	require.NoError(t, rows.Err())
	return out
}

func putEvent(t *testing.T, pool *pgxpool.Pool, id, typ string, client *string, at time.Time) {
	t.Helper()
	_, err := pool.Exec(context.Background(),
		`INSERT INTO msg_events (id, type, source, time, client_id, created_at)
		 VALUES ($1, $2, 'test://seen', $3, $4, $3)`, id, typ, at, client)
	require.NoError(t, err)
}

// The event projection records each batch's (type, client) pairs in
// msg_event_types_seen: once per pair, with the day of its newest event; a
// pair already recorded for the day is neither written nor locked; a later
// day moves the day forward and an older event never moves it back.
func TestEventProjection_RecordsTypesSeen(t *testing.T) {
	ctx := context.Background()
	pool := testpg.ScratchDB(t, "ev_types_seen")
	p := NewEventProjection(pool)
	acme, globex := "clt_seenacme001", "clt_seenglobex1"
	now := time.Now().UTC()
	today := now.Format(time.DateOnly)

	putEvent(t, pool, "0SEEN00000001", "crm:sales:order:created", &acme, now)
	putEvent(t, pool, "0SEEN00000002", "crm:sales:order:created", &acme, now)
	putEvent(t, pool, "0SEEN00000003", "crm:sales:order:created", &globex, now)
	putEvent(t, pool, "0SEEN00000004", "crm:sales:order:shipped", nil, now)
	n, err := p.step(ctx, 100)
	require.NoError(t, err)
	require.Equal(t, 4, n)

	first := typesSeen(t, pool)
	require.Len(t, first, 3, "one row per (type, client) pair")
	assert.Equal(t, seenRow{"crm:sales:order:created", acme, today, first[0].Version}, first[0])
	assert.Equal(t, seenRow{"crm:sales:order:created", globex, today, first[1].Version}, first[1])
	assert.Equal(t, seenRow{"crm:sales:order:shipped", "", today, first[2].Version}, first[2], "no client is ''")

	var read int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM msg_events_read`).Scan(&read))
	assert.Equal(t, 4, read, "the read rows are written as before")

	// The same pairs again the same day, and an older event of one: nothing
	// is written, and no row is locked.
	putEvent(t, pool, "0SEEN00000005", "crm:sales:order:created", &acme, now)
	putEvent(t, pool, "0SEEN00000006", "crm:sales:order:shipped", nil, now)
	// Three days back, clamped to the month so the row has a partition.
	older := now.AddDate(0, 0, -3)
	if older.Month() != now.Month() {
		older = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	}
	putEvent(t, pool, "0SEEN00000007", "crm:sales:order:created", &globex, older)
	n, err = p.step(ctx, 100)
	require.NoError(t, err)
	require.Equal(t, 3, n)
	assert.Equal(t, first, typesSeen(t, pool), "a pair already seen that day is neither rewritten nor locked")

	// A pair last seen on an earlier day moves forward once.
	_, err = pool.Exec(ctx, `UPDATE msg_event_types_seen SET last_seen_on = last_seen_on - 2 WHERE client_id = $1`, acme)
	require.NoError(t, err)
	putEvent(t, pool, "0SEEN00000008", "crm:sales:order:created", &acme, now)
	// And a new pair arrives beside it.
	putEvent(t, pool, "0SEEN00000009", "crm:sales:invoice:raised", &acme, now)
	n, err = p.step(ctx, 100)
	require.NoError(t, err)
	require.Equal(t, 2, n)
	after := typesSeen(t, pool)
	require.Len(t, after, 4)
	assert.Equal(t, "crm:sales:invoice:raised", after[0].Type)
	assert.Equal(t, today, after[0].Day)
	assert.Equal(t, today, after[1].Day, "seen again: the day moves forward")
	assert.Equal(t, first[1], after[2], "the other client's pair is untouched")
	assert.Equal(t, first[2], after[3])
}

// The partition manager prunes the pairs whose events have all been dropped:
// those last seen before the oldest month it keeps of msg_events_read.
func TestPartitionManager_PrunesEventTypesSeen(t *testing.T) {
	ctx := context.Background()
	pool := testpg.ScratchDB(t, "pm_types_seen")
	now := time.Now().UTC()
	floor := EventTypesSeenFloor(now, 90)
	for typ, day := range map[string]time.Time{
		"seen:a:b:gone":    floor.AddDate(0, 0, -1),
		"seen:a:b:edge":    floor,
		"seen:a:b:current": now,
	} {
		_, err := pool.Exec(ctx, `INSERT INTO msg_event_types_seen (type, client_id, last_seen_on) VALUES ($1, '', $2)`, typ, day)
		require.NoError(t, err)
	}

	_, _, err := NewPartitionManager(pool).pass(ctx)
	require.NoError(t, err)

	var left []string
	for _, r := range typesSeen(t, pool) {
		left = append(left, r.Type)
	}
	assert.Equal(t, []string{"seen:a:b:current", "seen:a:b:edge"}, left)
}
