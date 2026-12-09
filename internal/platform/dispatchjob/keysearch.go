package dispatchjob

import (
	"context"
	"fmt"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/searchkey"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/repocommon"
)

// KeyQuery is a search of dispatch jobs by a declared key and value for one
// client (see searchkey.Query).
type KeyQuery = searchkey.Query

// KeyResult is what a key search found.
type KeyResult struct {
	// Jobs are the matches that pass the caller's filters, newest first.
	Jobs []DispatchJob
	// CapReached: the match set was cut at the cap (searchkey.MaxMatches), so
	// these are the newest matches only. It is also set when exactly the cap
	// came back, which cannot be told apart from a cut.
	CapReached bool
}

// where renders the key match: jobs raised from the events found, or listed by
// their own key row.
func (m *keyMatch) where(f *repocommon.Filter) {
	ev := f.Arg(m.eventIDs)
	ids := make([]string, len(m.jobs))
	ats := make([]time.Time, len(m.jobs))
	for i, h := range m.jobs {
		ids[i], ats[i] = h.ID, h.CreatedAt
	}
	ji, ja := f.Arg(ids), f.Arg(ats)
	f.Cond(fmt.Sprintf(
		"(event_id = ANY($%d) OR (id, created_at) IN (SELECT k.i, k.c FROM unnest($%d::text[], $%d::timestamptz[]) AS k(i, c)))",
		ev, ji, ja))
}

// FindByKey finds the dispatch jobs of q.ClientID that a declared key and value
// lead to: the jobs raised from the events whose key matches (the index of
// msg_events_read has event_id; msg_event_search_keys finds the events), and the jobs
// with no event whose own metadata key matches (msg_dispatch_job_search_keys). The
// caller's other filters (subscription, status, code, time) then narrow the
// union, newest first, capped at searchkey.MaxMatches. accessibleClientIDs
// scopes the caller as FilterParams.AccessibleClientIDs does; a client outside
// it is refused (usecase.Authorization SCOPE_FORBIDDEN), not answered with an
// empty list. filters.Limit, Offset and Cursor do not apply.
func (r *Repository) FindByKey(ctx context.Context, q KeyQuery, accessibleClientIDs *[]string, filters FilterParams) (KeyResult, error) {
	if err := q.Validate(); err != nil {
		return KeyResult{}, err
	}
	if err := q.CheckScope(accessibleClientIDs); err != nil {
		return KeyResult{}, err
	}
	eventHits, eventCapped, err := q.Hits(ctx, r.pool, "msg_event_search_keys", "event_id")
	if err != nil {
		return KeyResult{}, err
	}
	jobHits, jobCapped, err := q.Hits(ctx, r.pool, "msg_dispatch_job_search_keys", "job_id")
	if err != nil {
		return KeyResult{}, err
	}
	res := KeyResult{CapReached: eventCapped || jobCapped}
	if len(eventHits) == 0 && len(jobHits) == 0 {
		return res, nil
	}
	eventIDs := make([]string, len(eventHits))
	for i, h := range eventHits {
		eventIDs[i] = h.ID
	}
	filters.AccessibleClientIDs = accessibleClientIDs
	filters.Limit = searchkey.MaxMatches
	filters.Offset = 0
	filters.Cursor = nil
	filters.AfterID = nil
	filters.SortAscending = false
	filters.byKey = &keyMatch{eventIDs: eventIDs, jobs: jobHits}
	res.Jobs, err = r.FindWithFilters(ctx, filters)
	if len(res.Jobs) >= searchkey.MaxMatches {
		res.CapReached = true
	}
	return res, err
}
