//go:build integration

package event_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/event"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
)

func TestMain(m *testing.M) { testpg.RunMain(m) }

// TestFindWithFilters_TenantScoping pins the SQL-side AccessibleClientIDs
// enforcement: a non-anchor's caller-controlled clientId filters may only
// narrow within its own tenants (plus platform-scoped rows) — never reach
// into another tenant's events.
func TestFindWithFilters_TenantScoping(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	repo := event.NewRepository(pool)

	const (
		typ     = "scope.test.event" // unique type so assertions see only our rows
		clientA = "clt_scopeevt0001"
		clientB = "clt_scopeevt0002"
	)
	seed := func(id string, clientID *string) {
		t.Helper()
		_, err := pool.Exec(ctx,
			`INSERT INTO msg_events_read (id, type, source, time, client_id, created_at)
			 VALUES ($1, $2, 'test://scoping', NOW(), $3, $4)`,
			id, typ, clientID, time.Now().UTC())
		require.NoError(t, err)
	}
	a, b := clientA, clientB
	seed("evtscopetest1", &a)  // tenant A
	seed("evtscopetest2", &b)  // tenant B
	seed("evtscopetest3", nil) // platform-scoped

	ids := func(rows []event.Event) []string {
		out := make([]string, 0, len(rows))
		for i := range rows {
			out = append(out, rows[i].ID)
		}
		return out
	}

	// Anchor (no scoping): all three.
	rows, err := repo.FindWithFilters(ctx, event.FilterParams{Types: []string{typ}})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"evtscopetest1", "evtscopetest2", "evtscopetest3"}, ids(rows))

	// Non-anchor with access to A: own tenant + platform-scoped, never B.
	accessible := []string{clientA}
	rows, err = repo.FindWithFilters(ctx, event.FilterParams{
		Types: []string{typ}, AccessibleClientIDs: &accessible,
	})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"evtscopetest1", "evtscopetest3"}, ids(rows))

	// The attack shape: non-anchor (access to A) explicitly filters for
	// tenant B's events. The scoping must intersect, yielding nothing.
	rows, err = repo.FindWithFilters(ctx, event.FilterParams{
		Types: []string{typ}, ClientIDs: []string{clientB}, AccessibleClientIDs: &accessible,
	})
	require.NoError(t, err)
	assert.Empty(t, ids(rows), "cross-tenant filter must not leak another tenant's events")

	// Filtering for both tenants narrows to the accessible one.
	rows, err = repo.FindWithFilters(ctx, event.FilterParams{
		Types: []string{typ}, ClientIDs: []string{clientA, clientB}, AccessibleClientIDs: &accessible,
	})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"evtscopetest1"}, ids(rows))
}

// TestFindWithFilters_CursorPages pins the keyset cursor: pages of the
// (created_at, id) order neither skip nor repeat a row, ties at the same
// instant included.
func TestFindWithFilters_CursorPages(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	repo := event.NewRepository(pool)
	const typ = "cursortest:events:list:made"
	// a partition always exists for the current month; a fixed date falls out of the window
	base := time.Now().UTC().Truncate(time.Second)
	at := []time.Duration{0, time.Second, 2 * time.Second, 2 * time.Second, 2 * time.Second, 3 * time.Second, 4 * time.Second}
	var want []string
	for i, d := range at {
		id := fmt.Sprintf("evcur%02d", i)
		_, err := pool.Exec(ctx, `INSERT INTO msg_events_read (id, type, source, time, created_at) VALUES ($1, $2, 'test://cursor', NOW(), $3)`, id, typ, base.Add(d))
		require.NoError(t, err)
		want = append(want, id)
	}
	slices.Reverse(want)
	var got []string
	var cur *event.ListCursor
	for range 10 {
		rows, err := repo.FindWithFilters(ctx, event.FilterParams{Types: []string{typ}, Limit: 2, Cursor: cur})
		require.NoError(t, err)
		if len(rows) == 0 {
			break
		}
		for i := range rows {
			got = append(got, rows[i].ID)
		}
		last := rows[len(rows)-1]
		cur = &event.ListCursor{CreatedAt: last.CreatedAt, ID: last.ID}
	}
	assert.Equal(t, want, got)
}

// TestFindRawByID pins the detail counterpart of FindRecentRaw (backs GET
// /bff/debug/events/{id}): it must read the WRITE-side msg_events row,
// context_data included — not the projected msg_events_read row, which
// drops context_data (that's what FindByID reads, and is the wrong table
// for this route). An unknown id is (nil, nil), not an error.
func TestFindRawByID(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	repo := event.NewRepository(pool)

	const id = "evtrawbyid001" // varchar(13) id column
	now := time.Now().UTC()
	_, err := pool.Exec(ctx,
		`INSERT INTO msg_events (id, spec_version, type, source, subject, time, data,
		        deduplication_id, client_id, message_group, correlation_id, causation_id,
		        context_data, created_at)
		 VALUES ($1, '1.0', 'rawbyid.test.event', 'test://rawbyid', 'subj-1', $2, '{"n":1}',
		        'dedup-rawbyid-1', 'clt_rawbyid0001', 'grp-1', 'corr-1', 'caus-1',
		        '[{"key":"principalId","value":"prn_x"}]', $2)`,
		id, now)
	require.NoError(t, err)

	got, err := repo.FindRawByID(ctx, id)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, id, got.ID)
	assert.Equal(t, "dedup-rawbyid-1", got.DeduplicationID)
	require.Len(t, got.Context, 1, "context_data must come back — the projected table this is NOT reading drops it")
	assert.Equal(t, "principalId", got.Context[0].Key)
	assert.Equal(t, "prn_x", got.Context[0].Value)

	// Same shape as the one row FindRecentRaw would return for this id —
	// the list and detail routes must agree.
	recent, err := repo.FindRecentRaw(ctx, 1000, nil)
	require.NoError(t, err)
	var fromList *event.Event
	for i := range recent {
		if recent[i].ID == id {
			fromList = &recent[i]
			break
		}
	}
	require.NotNil(t, fromList, "seeded row must appear in FindRecentRaw too")
	assert.Equal(t, *fromList, *got, "FindRawByID and FindRecentRaw must agree on this row's shape")

	missing, err := repo.FindRawByID(ctx, "evtrawbyidmissing")
	require.NoError(t, err)
	assert.Nil(t, missing, "unknown id is (nil, nil), not an error")
}

// TestInsertBatch_DedupCollisionDropsOnlyThatRow pins the ON CONFLICT DO
// NOTHING behavior: a duplicate deduplication_id drops just the colliding
// row — the rest of the batch still lands and no error surfaces (previously
// one collision aborted the entire pipelined batch).
func TestInsertBatch_DedupCollisionDropsOnlyThatRow(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	repo := event.NewRepository(pool)

	// The unique index is (deduplication_id, created_at), so colliding rows
	// must share the timestamp — as a same-payload retry does.
	now := time.Now().UTC()
	mk := func(id, dedupID string) event.Event {
		return event.Event{
			ID: id, SpecVersion: "1.0", Type: "dedup.test.event",
			Source: "test://dedup", Time: now, CreatedAt: now,
			Data: []byte(`{"k":1}`), DeduplicationID: dedupID,
		}
	}

	inserted, err := repo.InsertBatch(ctx, []event.Event{mk("evtdeduptest1", "dedup-collision-1")})
	require.NoError(t, err)
	require.Equal(t, 1, inserted)

	// Second batch: one collision + one fresh row.
	inserted, err = repo.InsertBatch(ctx, []event.Event{
		mk("evtdeduptest2", "dedup-collision-1"), // same dedup id → dropped
		mk("evtdeduptest3", "dedup-collision-2"), // fresh → lands
	})
	require.NoError(t, err, "a dedup collision must not fail the batch")
	assert.Equal(t, 1, inserted, "only the non-colliding row counts")

	var count int
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM msg_events WHERE type = 'dedup.test.event'`).Scan(&count))
	assert.Equal(t, 2, count, "original + fresh row; collision dropped")
}

// TestInsertBatch_DedupAcrossRequests pins the real-world retry: the outbox
// re-sends the same deduplication_id in a later request, so created_at
// differs and the (deduplication_id, created_at) unique index cannot catch
// it. InsertBatch must drop it anyway, and must also drop a repeat inside
// one batch whose created_at differs (first occurrence wins).
func TestInsertBatch_DedupAcrossRequests(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	repo := event.NewRepository(pool)

	mk := func(id, dedupID string, at time.Time) event.Event {
		return event.Event{
			ID: id, SpecVersion: "1.0", Type: "dedup.xreq.event",
			Source: "test://dedup", Time: at, CreatedAt: at,
			Data: []byte(`{"k":1}`), DeduplicationID: dedupID,
		}
	}
	t0 := time.Now().UTC().Add(-time.Minute)

	inserted, err := repo.InsertBatch(ctx, []event.Event{mk("evtxreq1", "xreq-1", t0)})
	require.NoError(t, err)
	require.Equal(t, 1, inserted)

	// Later request, later created_at, same dedup id → dropped. A fresh id
	// repeated within the batch with different timestamps → one row.
	t1 := t0.Add(time.Second)
	inserted, err = repo.InsertBatch(ctx, []event.Event{
		mk("evtxreq2", "xreq-1", t1),
		mk("evtxreq3", "xreq-2", t1),
		mk("evtxreq4", "xreq-2", t1.Add(time.Millisecond)),
		mk("evtxreq5", "", t1), // no dedup id → always kept
	})
	require.NoError(t, err)
	assert.Equal(t, 2, inserted, "xreq-2 once + the id-less event")

	var count int
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM msg_events WHERE type = 'dedup.xreq.event'`).Scan(&count))
	assert.Equal(t, 3, count)
	var kept string
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT id FROM msg_events WHERE deduplication_id = 'xreq-2'`).Scan(&kept))
	assert.Equal(t, "evtxreq3", kept, "first occurrence wins")
}

// A deduplication id is recognised only within event.DeduplicationWindow: a
// repeat of an event stored inside it is dropped, a repeat of one stored
// before it is a new event. The bound is what lets the lookup open only the
// last few days' partitions.
func TestInsertBatch_DedupLooksBackOnlyTheWindow(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	repo := event.NewRepository(pool)

	mk := func(id, dedupID string, at time.Time) event.Event {
		return event.Event{
			ID: id, SpecVersion: "1.0", Type: "dedup.window.event",
			Source: "test://dedup", Time: at, CreatedAt: at,
			Data: []byte(`{"k":1}`), DeduplicationID: dedupID,
		}
	}
	now := time.Now().UTC()
	inside := now.Add(-event.DeduplicationWindow + time.Hour)
	before := now.Add(-event.DeduplicationWindow - 3*time.Hour)
	// Just outside DeduplicationWindow, yet inside deduplicationLookupSlack (1h):
	// InsertBatch must treat a repeat as new AND IDsByDeduplicationID must return
	// the newly inserted event rather than the older row inside the slack margin.
	inSlack := now.Add(-event.DeduplicationWindow - 30*time.Minute)
	inserted, err := repo.InsertBatch(ctx, []event.Event{
		mk("evtwin1", "win-inside", inside),
		mk("evtwin2", "win-before", before),
		mk("evtwin5", "win-slack", inSlack),
	})
	require.NoError(t, err)
	require.Equal(t, 3, inserted)

	inserted, err = repo.InsertBatch(ctx, []event.Event{
		mk("evtwin3", "win-inside", now),
		mk("evtwin4", "win-before", now),
		mk("evtwin6", "win-slack", now),
	})
	require.NoError(t, err)
	assert.Equal(t, 2, inserted, "repeats of events stored before the window are new")

	var ids []string
	rows, err := pool.Query(ctx, `SELECT id FROM msg_events WHERE type = 'dedup.window.event' ORDER BY id`)
	require.NoError(t, err)
	for rows.Next() {
		var id string
		require.NoError(t, rows.Scan(&id))
		ids = append(ids, id)
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, []string{"evtwin1", "evtwin2", "evtwin4", "evtwin5", "evtwin6"}, ids)

	// The reads that answer "which event is this record" keep to the window too.
	stored, err := repo.IDsByDeduplicationID(ctx, []string{"win-inside", "win-before", "win-slack", "win-absent"})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"win-inside": "evtwin1", "win-before": "evtwin4", "win-slack": "evtwin6"}, stored)
	found, err := repo.FindByDeduplicationID(ctx, "win-inside")
	require.NoError(t, err)
	require.NotNil(t, found)
	assert.Equal(t, "evtwin1", found.ID)
}

// DistinctValues answers from msg_event_types_seen, scoped as the list is: a
// client viewer gets the values of its own clients' events and of client-less
// events of ordinary applications, never another tenant's nor those of the
// platform's client-less events; an anchor gets every value. The events read
// table is not read.
func TestDistinctValues_FromTypesSeen_TenantScoped(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	repo := event.NewRepository(pool)
	sfx := strings.ToLower(tsid.GenerateUntyped())
	mine, other := "clt_dvm"+sfx[:10], "clt_dvo"+sfx[:10]
	appMine, appOther, appShared := "dvm"+sfx, "dvo"+sfx, "dvs"+sfx
	for _, row := range []struct{ typ, client string }{
		{appMine + ":sales:order:created", mine},
		{appMine + ":billing:invoice:raised", mine},
		{appOther + ":sales:order:created", other},
		{appShared + ":ops:batch:closed", ""},
		{appShared + ":ops:batch:closed", other},
		{"platform:dv" + sfx + ":client:created", mine},
		{"platform:dv" + sfx + ":role:updated", ""},
		{"dvshort" + sfx, mine}, // a type of one segment: no subdomain, no aggregate
	} {
		_, err := pool.Exec(ctx, `INSERT INTO msg_event_types_seen (type, client_id, last_seen_on) VALUES ($1, $2, CURRENT_DATE)`, row.typ, row.client)
		require.NoError(t, err)
	}
	values := func(column string, scope *[]string) []string {
		t.Helper()
		out, err := repo.DistinctValues(ctx, column, 1000, scope)
		require.NoError(t, err)
		var own []string // the shared database holds other tests' pairs too
		for _, v := range out {
			if strings.Contains(v, sfx[:10]) || v == "platform" {
				own = append(own, v)
			}
		}
		return own
	}
	scoped := &[]string{mine}

	assert.Equal(t, []string{
		appMine + ":billing:invoice:raised", appMine + ":sales:order:created",
		appShared + ":ops:batch:closed", "dvshort" + sfx,
		"platform:dv" + sfx + ":client:created",
	}, values("type", scoped), "own clients' types and client-less ones of ordinary applications")
	assert.Equal(t, []string{appMine, appShared, "dvshort" + sfx, "platform"}, values("application", scoped))
	assert.Equal(t, []string{"dv" + sfx}, values("subdomain", scoped), "only the values that name this run (the platform event's)")
	assert.Equal(t, []string{mine}, values("client_id", scoped))

	all := values("type", nil)
	assert.Contains(t, all, appOther+":sales:order:created")
	assert.Contains(t, all, "platform:dv"+sfx+":role:updated")
	assert.Len(t, all, 7, "an anchor sees every type, each once")
	assert.Subset(t, values("client_id", nil), []string{mine, other})

	limited, err := repo.DistinctValues(ctx, "type", 2, nil)
	require.NoError(t, err)
	assert.Len(t, limited, 2)

	for _, column := range []string{"source", "subject", "correlation_id", "type; DROP TABLE msg_events"} {
		_, err := repo.DistinctValues(ctx, column, 10, nil)
		assert.Error(t, err, column)
	}

	// The read is of the lookup alone.
	for _, scope := range []*[]string{nil, scoped} {
		q, args := event.DistinctSQL("type", 200, scope)
		var raw []byte
		require.NoError(t, pool.QueryRow(ctx, "EXPLAIN (FORMAT JSON) "+q, args...).Scan(&raw))
		assert.Contains(t, string(raw), "msg_event_types_seen")
		assert.NotContains(t, string(raw), "msg_events_read", "%s", raw)
	}
}
