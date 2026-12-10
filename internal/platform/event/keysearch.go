package event

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/searchkey"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/repocommon"
)

// KeyQuery is a search of events by a declared key and value for one client
// (see searchkey.Query).
type KeyQuery = searchkey.Query

// KeyResult is what a key search found.
type KeyResult struct {
	// Events are the matches that pass the caller's filters, newest first, with
	// no data.
	Events []Event
	// CapReached: the key matched more events than the cap (KeyQuery.Limit, at
	// most searchkey.MaxMatches), so these are the newest matches only.
	CapReached bool
}

// nonPlatformEventHitsSQL builds the key lookup for a non-anchor caller
// searching client-less events (NoClient): joining msg_events_read by its
// partition-pruned primary key (id, created_at) excludes platform:* control-
// plane events BEFORE the cap, so hidden platform events can neither crowd out
// visible application events nor leak CapReached = true.
func nonPlatformEventHitsSQL(q KeyQuery) (string, []any) {
	var f repocommon.Filter
	f.Eq("k.client_id", "")
	f.Eq("k.key", q.Key)
	f.Eq("k.value", q.Value)
	if q.Since != nil {
		f.Clause("k.created_at >= $%d", *q.Since)
	}
	if q.Until != nil {
		f.Clause("k.created_at < $%d", *q.Until)
	}
	f.Cond("e.application IS DISTINCT FROM 'platform'")
	limit := q.EffectiveLimit()
	sql := `SELECT k.event_id, k.created_at FROM msg_event_search_keys k` +
		` JOIN msg_events_read e ON e.id = k.event_id AND e.created_at = k.created_at` +
		f.Where() +
		fmt.Sprintf(` ORDER BY k.created_at DESC, k.event_id DESC LIMIT $%d`, f.Arg(limit+1))
	return sql, f.Args()
}

func (r *Repository) nonPlatformEventHits(ctx context.Context, q KeyQuery) ([]searchkey.Hit, bool, error) {
	sql, args := nonPlatformEventHitsSQL(q)
	rows, err := r.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, false, fmt.Errorf("key search: %w", err)
	}
	hits, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (searchkey.Hit, error) {
		var h searchkey.Hit
		err := row.Scan(&h.ID, &h.CreatedAt)
		return h, err
	})
	if err != nil {
		return nil, false, fmt.Errorf("key search: %w", err)
	}
	limit := q.EffectiveLimit()
	if len(hits) > limit {
		return hits[:limit], true, nil
	}
	return hits, false, nil
}

// FindByKey finds the events of q.ClientID whose declared key q.Key has the
// value q.Value (a key is searchable from its declaration on; earlier events are
// not found). Two steps:
// the key index (msg_event_search_keys) gives the newest matching (event, created_at)
// pairs, then those events are read from msg_events_read by primary key with
// filters applied, so the caller's other filters (event type, application,
// time) narrow a small set. accessibleClientIDs scopes the caller as
// FilterParams.AccessibleClientIDs does; a client outside it is refused
// (usecase.Authorization SCOPE_FORBIDDEN), not answered with an empty list.
// filters.Limit, Offset and Cursor do not apply: the result is the whole
// capped match set.
func (r *Repository) FindByKey(ctx context.Context, q KeyQuery, accessibleClientIDs *[]string, filters FilterParams) (KeyResult, error) {
	if err := q.Validate(); err != nil {
		return KeyResult{}, err
	}
	if err := q.CheckScope(accessibleClientIDs); err != nil {
		return KeyResult{}, err
	}
	var (
		hits   []searchkey.Hit
		capped bool
		err    error
	)
	if accessibleClientIDs != nil && q.ClientID == searchkey.NoClient {
		hits, capped, err = r.nonPlatformEventHits(ctx, q)
	} else {
		hits, capped, err = q.Hits(ctx, r.pool, "msg_event_search_keys", "event_id")
	}
	if err != nil {
		return KeyResult{}, err
	}
	res := KeyResult{CapReached: capped}
	if len(hits) == 0 {
		return res, nil
	}
	filters.AccessibleClientIDs = accessibleClientIDs
	filters.WithoutData = true
	filters.Limit = searchkey.MaxMatches
	filters.Offset = 0
	filters.Cursor = nil
	filters.byKeyHits = hits
	res.Events, err = r.FindWithFilters(ctx, filters)
	return res, err
}
