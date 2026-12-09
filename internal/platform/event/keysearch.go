package event

import (
	"context"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/searchkey"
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
	hits, capped, err := q.Hits(ctx, r.pool, "msg_event_search_keys", "event_id")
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
