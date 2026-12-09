package dispatchjob

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/searchkey"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/payloadstore"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/repocommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// Repository owns msg_dispatch_jobs (the lean write table) plus the
// msg_dispatch_job_attempts history, and serves filtered reads from the
// denormalized msg_dispatch_jobs_read projection (owned by internal/stream's
// projector). The write table keeps only transactional indexes (migration
// 015), so the user-facing list / by-event / filter-options reads go to the
// projection — mirroring the events repo.
// The detail view (FindByID) and the debug raw view (FindRecentRaw) stay on
// the write table because they need the un-projected payload/metadata.
//
// FindWithFilters + DistinctValues + FindByEventID + FindRecentRaw stay
// hand-rolled (dynamic SQL); the reads otherwise go through *dbq.Queries. Every
// WRITE of msg_dispatch_jobs goes through the Lifecycle (lifecycle.go).
type Repository struct {
	pool *pgxpool.Pool // retained for FindWithFilters + DistinctValues + the reads
	q    *dbq.Queries
	lc   *Lifecycle // the one writer of msg_dispatch_jobs
	// payloads resolves the payload of a job of the new shape whose payload
	// was offloaded (ResolvePayload). nil: such a payload is
	// payloadstore.ErrStoreNotConfigured; every other job reads as without it.
	payloads *payloadstore.Service
}

// NewRepository wires a repo.
func NewRepository(pool *pgxpool.Pool) *Repository {
	return &Repository{pool: pool, q: dbq.New(pool), lc: NewLifecycle(pool)}
}

// UsePayloads gives the repository the payload service ResolvePayload reads
// offloaded payloads through (docs/payload-offload-design.md). Called once at
// startup, before the repository serves anything; returns r.
func (r *Repository) UsePayloads(s *payloadstore.Service) *Repository {
	r.payloads = s
	return r
}

// Payloads is the repository's payload service: what decides the largest
// payload accepted and the request caps derived from it
// (payloadstore.Service.MaxPayloadBytes). Nil for a nil repository or one
// given none, which the service's methods answer with the defaults.
func (r *Repository) Payloads() *payloadstore.Service {
	if r == nil {
		return nil
	}
	return r.payloads
}

// FilterParams is the query DTO for /api/dispatch-jobs.
//
// The plural slice fields back the SPA's CSV multi-filters
// (clientIds/statuses/codes). `Source` is a free-text source filter.
// applications/subdomains/aggregates match the projection's real
// application/subdomain/aggregate columns (split_part of `code`), so the
// facets filter by indexed equality rather than code-prefix LIKEs.
type FilterParams struct {
	Status         *string
	ClientID       *string
	DispatchPoolID *string
	SubscriptionID *string
	Code           *string
	Source         *string
	// MessageGroup narrows to one ordered group — the grid's way of following
	// an aggregate's jobs in sequence (2026-09-22). Exact match; the read
	// projection indexes message_group.
	MessageGroup *string
	Since        *time.Time
	Until        *time.Time
	// SortAscending flips the created_at ordering (default: newest first).
	SortAscending bool
	Limit         int
	Offset        int

	// CSV multi-filters from the SPA.
	ClientIDs    []string
	Statuses     []string
	Codes        []string
	Applications []string
	Subdomains   []string
	Aggregates   []string

	// EventTypes keeps jobs whose code is one of them. A job's code IS its
	// event type for a job the event fan-out raises (the event's type), and the
	// caller's own job code for an SDK or fn.dispatch job, so this is the same
	// column as Code/Codes under the name the event-type lens uses; both apply
	// when both are set. Served by idx_msg_dispatch_jobs_read_code_created.
	EventTypes []string
	// SubscriptionIDs keeps jobs of any of these subscriptions.
	SubscriptionIDs []string

	// Subscription and connection references by name rather than id. They are
	// resolved to ids first (Repository.ResolveRefs: one lookup on the small
	// subscription/connection tables) so the job query is a plain
	// subscription_id / connection_id predicate with no join. A trailing * makes
	// the value a prefix; otherwise it is exact. Until ResolveRefs has run, a
	// params value carrying one matches nothing (fail closed).
	SubscriptionCode *string
	SubscriptionName *string // case-insensitive
	ConnectionCode   *string
	// ConnectionID keeps the jobs delivered through this connection: jobs that
	// name it themselves (fn.dispatch) and the jobs of its subscriptions.
	ConnectionID *string

	// refs is what ResolveRefs resolved.
	refs *resolvedRefs

	// AccessibleClientIDs: a non-nil pointer scopes results to
	// platform-scoped jobs (client_id IS NULL) plus jobs whose client_id is
	// in the set; nil means no access scoping (anchor). Mirrors
	// scheduledjob/event FilterParams — enforced in SQL so the caller's
	// clientId/clientIds filters can only narrow within the principal's own
	// tenants, never reach across them.
	AccessibleClientIDs *[]string

	// AccessibleApplications: a non-nil pointer scopes results to jobs whose
	// application (the first segment of the code) is one of the codes; nil
	// means no application scoping. Set for a caller confined to its own
	// applications (F20). Applied in SQL, so no caller filter can widen it.
	AccessibleApplications *[]string

	// StatusIn keeps only jobs in one of these statuses, on top of Status /
	// Statuses (both must hold). The requeue-by-filter id walk sets it to the
	// statuses a requeue may reset, so the walk never hands over a job the
	// status guard would skip.
	StatusIn []string

	// ExcludePlatformScoped drops platform-scoped jobs (client_id IS NULL):
	// the requeue-by-filter id walk sets it for a caller that may see those
	// jobs but may not requeue them.
	ExcludePlatformScoped bool
	// AfterID keeps only jobs whose id sorts after it — the keyset cursor of
	// the requeue-by-filter id walk.
	AfterID *string
	// Cursor keeps only jobs after it in the list's order (created_at, then
	// id; newest first unless SortAscending) — the keyset cursor of a paged
	// list (the /ui dispatch-jobs page's "Older"). Not part of the match
	// count or the requeue-by-filter walk, which ignore paging.
	Cursor *ListCursor

	// byKey restricts the list to the jobs of a key search (FindByKey): jobs
	// raised from these events, and these jobs by primary key. Unexported so
	// only a key search sets it.
	byKey *keyMatch
}

// keyMatch is the record set a key search found.
type keyMatch struct {
	eventIDs []string
	jobs     []searchkey.Hit
}

// ListCursor is a position in the list's (created_at, id) order: the last
// row of the page before.
type ListCursor struct {
	CreatedAt time.Time
	ID        string
}

// cursorCond renders the keyset condition for p.Cursor. The plain range on
// created_at comes first so the created_at index and partition pruning
// apply; the OR breaks ties at the same instant by id.
func (p FilterParams) cursorCond(f *repocommon.Filter) {
	if p.Cursor == nil {
		return
	}
	at, id := f.Arg(p.Cursor.CreatedAt), f.Arg(p.Cursor.ID)
	if p.SortAscending {
		f.Cond(fmt.Sprintf("created_at >= $%d AND (created_at > $%d OR id > $%d)", at, at, id))
		return
	}
	f.Cond(fmt.Sprintf("created_at <= $%d AND (created_at < $%d OR id < $%d)", at, at, id))
}

// excludesCompleted reports that one of the status filters is set and cannot
// match COMPLETED, so no COMPLETED job can match the filter as a whole (the
// status filters are ANDed).
func (p FilterParams) excludesCompleted() bool {
	const completed = string(common.DispatchCompleted)
	return (p.Status != nil && *p.Status != completed) ||
		(len(p.Statuses) > 0 && !slices.Contains(p.Statuses, completed)) ||
		(len(p.StatusIn) > 0 && !slices.Contains(p.StatusIn, completed))
}

// where renders the filter's conditions. The list, the match count and the
// id walk all build their WHERE here, so they cannot select different rows.
func (p FilterParams) where() repocommon.Filter {
	var f repocommon.Filter
	f.EqPtr("status", p.Status)
	f.Any("status", p.Statuses)
	f.Any("status", p.StatusIn)
	if p.excludesCompleted() {
		// The status indexes hold only the jobs that are not COMPLETED
		// (migration 181). The literal lets the planner prove that predicate
		// when the statuses above are parameters (a generic plan); it removes
		// no row the filters above keep.
		f.Cond("status <> 'COMPLETED'")
	}
	f.EqPtr("client_id", p.ClientID)
	f.Any("client_id", p.ClientIDs)
	if p.AccessibleClientIDs != nil {
		// SECURITY: SQL-level tenant scoping — platform-scoped rows plus the
		// principal's own tenants. Parenthesization matters: the OR group
		// must AND with the caller's other filters.
		f.Clause("(client_id IS NULL OR client_id = ANY($%d))", *p.AccessibleClientIDs)
	}
	if p.ExcludePlatformScoped {
		f.Cond("client_id IS NOT NULL")
	}
	f.EqPtr("dispatch_pool_id", p.DispatchPoolID)
	f.EqPtr("subscription_id", p.SubscriptionID)
	f.EqPtr("code", p.Code)
	f.Any("code", p.Codes)
	f.EqPtr("source", p.Source)
	f.EqPtr("message_group", p.MessageGroup)
	if p.AccessibleApplications != nil {
		f.Clause("application = ANY($%d)", *p.AccessibleApplications)
	}
	// Facets filter the projection's real columns (split_part of code), backed
	// by their own indexes — replacing the old leading-wildcard code LIKEs.
	f.Any("application", p.Applications)
	f.Any("subdomain", p.Subdomains)
	f.Any("aggregate", p.Aggregates)
	f.Any("code", p.EventTypes)
	f.Any("subscription_id", p.SubscriptionIDs)
	p.refsWhere(&f)
	if p.Since != nil {
		f.Clause("created_at >= $%d", *p.Since)
	}
	if p.Until != nil {
		f.Clause("created_at <= $%d", *p.Until)
	}
	if p.AfterID != nil {
		f.Clause("id > $%d", *p.AfterID)
	}
	if p.byKey != nil {
		p.byKey.where(&f)
	}
	return f
}

// MatchBucket is one (status, client) group of the jobs a filter matches.
type MatchBucket struct {
	Status   string
	ClientID *string
	Count    int64
}

// CountMatchesSQL renders the match count for p, for plan tests.
func CountMatchesSQL(p FilterParams) (string, []any) {
	f := p.where()
	return `SELECT status, client_id, count(*) FROM msg_dispatch_jobs_read` + f.Where() +
		` GROUP BY status, client_id`, f.Args()
}

// CountMatches counts the jobs p matches, grouped by status and client, so a
// caller can apply its own per-client rule to each group. Reads the
// projection, like the list.
func (r *Repository) CountMatches(ctx context.Context, p FilterParams) ([]MatchBucket, error) {
	q, args := CountMatchesSQL(p)
	rows, err := r.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (MatchBucket, error) {
		var b MatchBucket
		err := row.Scan(&b.Status, &b.ClientID, &b.Count)
		return b, err
	})
}

// MatchingIDsSQL renders one page of the id walk for p, for plan tests.
func MatchingIDsSQL(p FilterParams, limit int) (string, []any) {
	f := p.where()
	q := `SELECT id FROM msg_dispatch_jobs_read` + f.Where() + ` ORDER BY id`
	q += fmt.Sprintf(" LIMIT $%d", f.Arg(limit))
	return q, f.Args()
}

// MatchingIDs returns up to limit ids of the jobs p matches, in id order,
// starting after p.AfterID. Walking by id means a job that stops matching
// while the walk runs (it was just requeued) cannot shift the next page:
// every page starts strictly after the last id already handed out.
func (r *Repository) MatchingIDs(ctx context.Context, p FilterParams, limit int) ([]string, error) {
	q, args := MatchingIDsSQL(p, limit)
	rows, err := r.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// FindByID loads a single job (write table). A job of the new shape comes with
// its payload row joined by primary key: a payload held in the database is in
// Payload, an offloaded one is not read (Payload nil, see
// DispatchJob.PayloadOffloaded). The payload store is never called here: the
// claim, the status transitions and the operator actions load jobs through
// FindByID and need no payload. A caller that needs the bytes calls
// ResolvePayload (delivery, the delivery plan, the payload edit) or
// ResolvePayloadForView (a read of one job that returns it).
func (r *Repository) FindByID(ctx context.Context, id string) (*DispatchJob, error) {
	res, err := r.q.DispatchJobFindByID(ctx, id)
	row, err := repocommon.One(res, err, "dispatch_job repo")
	if row == nil || err != nil {
		return nil, err
	}
	return findByIDRowToJob(*row)
}

// FindByEventID lists jobs spawned by a single event. Used for the
// frontend's "event detail → which dispatch jobs did this event create?"
// drill-down (GET /api/dispatch-jobs/event/{eventId}). Reads the projection
// (slim DispatchJobRead shape) — backed by idx_msg_dispatch_jobs_read_event_id.
func (r *Repository) FindByEventID(ctx context.Context, eventID string) ([]DispatchJob, error) {
	rows, err := r.pool.Query(ctx, readSelect+` WHERE event_id = $1 ORDER BY created_at DESC`, eventID)
	if err != nil {
		return nil, err
	}
	collected, err := pgx.CollectRows(rows, pgx.RowToStructByName[readRow])
	if err != nil {
		return nil, err
	}
	// A corrupted kind/status/retry_strategy on any one row fails the WHOLE
	// list read (X-06: "a list containing the row fails too") rather than
	// silently skipping or coercing that row.
	out := make([]DispatchJob, 0, len(collected))
	for _, rr := range collected {
		j, err := readRowToJob(rr)
		if err != nil {
			return nil, err
		}
		out = append(out, *j)
	}
	return out, nil
}

// readSelect is the slim projection column set shared by the filtered list
// and by-event reads. msg_dispatch_jobs_read omits payload / schema_id /
// payload_content_type / data_only — the DispatchJobRead wire shape doesn't
// surface them. metadata and descriptor ARE projected (migration 057): the
// grid shows both. Columns map to readRow by db tag (order cosmetic).
const readSelect = `SELECT id, external_id, source, kind, code, subject,
	event_id, correlation_id, target_url, protocol, service_account_id,
	client_id, subscription_id, mode, dispatch_pool_id, message_group,
	sequence, timeout_seconds, status, max_retries, retry_strategy,
	scheduled_for, expires_at, attempt_count, last_attempt_at, completed_at,
	duration_millis, last_error, idempotency_key, descriptor, metadata,
	created_at, updated_at
	FROM msg_dispatch_jobs_read`

// ListSQL renders the list statement for p, for plan tests.
func ListSQL(p FilterParams) (string, []any) {
	f := p.where()
	p.cursorCond(&f)
	// id breaks ties at the same instant, so the order is total and a
	// keyset cursor (Cursor) neither skips nor repeats a row.
	order := " ORDER BY created_at DESC, id DESC"
	if p.SortAscending {
		order = " ORDER BY created_at ASC, id ASC"
	}
	q := readSelect + f.Where() + order
	// A size above the cap is clamped to it; no size is the default 100.
	limit := min(p.Limit, 1000)
	if limit <= 0 {
		limit = 100
	}
	q += fmt.Sprintf(" LIMIT $%d", f.Arg(limit))
	if p.Offset > 0 {
		q += fmt.Sprintf(" OFFSET $%d", f.Arg(p.Offset))
	}
	return q, f.Args()
}

// FindWithFilters returns dispatch jobs matching non-nil filters, ordered
// most-recent first. Powers the frontend's job list view (GET
// /api/dispatch-jobs). Reads the msg_dispatch_jobs_read projection — the write
// table carries no query indexes (migration 015). Hand-rolled dynamic query.
func (r *Repository) FindWithFilters(ctx context.Context, p FilterParams) ([]DispatchJob, error) {
	q, args := ListSQL(p)
	rows, err := r.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	collected, err := pgx.CollectRows(rows, pgx.RowToStructByName[readRow])
	if err != nil {
		return nil, err
	}
	// A corrupted kind/status/retry_strategy on any one row fails the WHOLE
	// list read (X-06: "a list containing the row fails too") rather than
	// silently skipping or coercing that row.
	out := make([]DispatchJob, 0, len(collected))
	for _, rr := range collected {
		j, err := readRowToJob(rr)
		if err != nil {
			return nil, err
		}
		out = append(out, *j)
	}
	return out, nil
}

// FindRecentRaw returns the most-recent `limit` jobs straight from the
// write-side msg_dispatch_jobs table, including payload + metadata. A job of
// the new shape carries the payload its payload row holds in the database; an
// offloaded payload is left out (DispatchJob.PayloadOffloaded) and the payload
// store is never called, whatever the page size. Powers the
// debug raw-job view (GET /bff/debug/dispatch-jobs), which needs the
// un-projected envelope the read projection drops. Mirrors the events repo's
// FindRecentRaw. Ordered most-recent first.
//
// accessibleClientIDs scopes the rows as FilterParams.AccessibleClientIDs
// scopes the list: a non-nil set keeps platform-scoped jobs (client_id IS NULL)
// plus the caller's own tenants'; nil means every job (anchor).
func (r *Repository) FindRecentRaw(ctx context.Context, limit int, accessibleClientIDs *[]string) ([]DispatchJob, error) {
	limit = min(limit, 1000)
	if limit <= 0 {
		limit = 100
	}
	var f repocommon.Filter
	if accessibleClientIDs != nil {
		f.Clause("(client_id IS NULL OR client_id = ANY($%d))", *accessibleClientIDs)
	}
	rows, err := r.pool.Query(ctx, recentRawSQL(f.Where(), f.Arg(limit)), f.Args()...)
	if err != nil {
		return nil, err
	}
	collected, err := pgx.CollectRows(rows, pgx.RowToStructByName[dbq.DispatchJobFindByIDRow])
	if err != nil {
		return nil, err
	}
	// A corrupted kind/status/retry_strategy on any one row fails the WHOLE
	// list read (X-06: "a list containing the row fails too") rather than
	// silently skipping or coercing that row.
	out := make([]DispatchJob, 0, len(collected))
	for _, row := range collected {
		j, err := findByIDRowToJob(row)
		if err != nil {
			return nil, err
		}
		out = append(out, *j)
	}
	return out, nil
}

// recentRawSQL is FindRecentRaw's statement: the page of msg_dispatch_jobs
// (where, newest first, LIMIT $limitArg) chosen first, in a subquery, and only
// then each of its rows joined to its payload row by primary key
// (payloadJoin), so the join cannot change how the page is found. The columns
// are DispatchJobFindByIDRow's.
func recentRawSQL(where string, limitArg int) string {
	return `SELECT j.*, ` + payloadJoinColumns + `
		  FROM (SELECT id, external_id, source, kind, code, subject, event_id,
		               correlation_id, metadata, target_url, protocol, payload,
		               payload_content_type, data_only, service_account_id, client_id,
		               subscription_id, mode, dispatch_pool_id, message_group, sequence,
		               timeout_seconds, schema_id, status, max_retries, retry_strategy,
		               scheduled_for, expires_at, attempt_count, last_attempt_at,
		               completed_at, duration_millis, last_error, idempotency_key,
		               queue, descriptor, connection_id, not_before, created_at, updated_at,
		               payload_id
		          FROM msg_dispatch_jobs` + where +
		fmt.Sprintf(` ORDER BY created_at DESC LIMIT $%d) j`, limitArg) +
		payloadJoin + ` ORDER BY j.created_at DESC`
}

// payloadJoin joins a page of jobs (alias j) to their payload rows: a
// primary-key probe of msg_payloads per row, with the job's own created_at
// (docs/payload-offload-design.md, section 3.1), skipped for a legacy row
// (payload_id NULL). LATERAL keeps it a probe per row whatever the planner
// thinks of the tables' sizes. payloadJoinColumns are the joined columns,
// named as DispatchJobFindByIDRow names them.
const (
	payloadJoin = `
		  LEFT JOIN LATERAL (SELECT p.data, p.ref, p.size FROM msg_payloads p
		                      WHERE j.payload_id IS NOT NULL AND p.id = j.payload_id AND p.created_at = j.created_at) p ON TRUE`
	payloadJoinColumns = `p.data AS payload_data, p.ref AS payload_ref, p.size AS payload_size`
)

// distinctStatuses are the statuses DistinctValues lists for "status": the
// canonical set, in the order the old SELECT DISTINCT ... ORDER BY 1 gave. The
// legacy aliases ERROR and IN_PROGRESS are not listed.
var distinctStatuses = []string{
	string(common.DispatchCancelled), string(common.DispatchCompleted), string(common.DispatchExpired),
	string(common.DispatchFailed), string(common.DispatchPending), string(common.DispatchProcessing),
	string(common.DispatchQueued),
}

// distinctColumns are the lookup columns DistinctValues answers for besides
// status.
var distinctColumns = map[string]bool{
	"code": true, "client_id": true, "dispatch_pool_id": true, "subscription_id": true, "kind": true,
}

// DistinctValues lists up to `limit` distinct values for a whitelisted column,
// of the jobs a caller with accessibleClientIDs can see (nil: every job, for an
// anchor) seen since `since`. Powers GET /api/dispatch-jobs/filter-options and
// the /ui dispatch jobs page's facets. The column is whitelisted, never
// untrusted SQL.
//
// "status" is the fixed set of canonical statuses and sends no statement. The
// other columns are read from msg_dispatch_job_values_seen, the combinations
// the projection records as it writes msg_dispatch_jobs_read (migration 182):
// a few rows per event type and client, whatever the job volume.
// msg_dispatch_jobs_read is never read for this; a DISTINCT over it read every
// job in the window.
//
// The window is by day: since keeps the values last seen on or after its UTC
// date. until is not applied: a value last seen after until may also have
// occurred inside the window and the table cannot tell, so it is listed;
// choosing it then finds nothing, which is harmless. Tenant scope is the
// list's: a non-nil set keeps the no-client rows plus the caller's own clients.
func (r *Repository) DistinctValues(ctx context.Context, column string, limit int, accessibleClientIDs *[]string, since, until *time.Time) ([]string, error) {
	if column == "status" {
		return slices.Clone(distinctStatuses), nil
	}
	if !distinctColumns[column] {
		return nil, fmt.Errorf("dispatch_job repo: column %q not allowed", column)
	}
	q, args := DistinctSQL(column, limit, accessibleClientIDs, since)
	rows, err := r.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// DistinctSQL renders DistinctValues' statement for one of the lookup columns
// (not status). Exported for plan and statement tests.
func DistinctSQL(column string, limit int, accessibleClientIDs *[]string, since *time.Time) (string, []any) {
	limit = min(limit, 1000)
	if limit <= 0 {
		limit = 200
	}
	// SECURITY: tenant scoping as the list's (FilterParams.AccessibleClientIDs):
	// a non-nil set keeps the no-client rows ('' in the lookup) plus the
	// caller's own tenants, so a client user never sees another tenant's values.
	scope, args := "", []any{limit}
	if accessibleClientIDs != nil {
		args = append(args, *accessibleClientIDs)
		scope += fmt.Sprintf(" AND (client_id = '' OR client_id = ANY($%d))", len(args))
	}
	if since != nil {
		args = append(args, *since)
		scope += fmt.Sprintf(" AND last_seen_on >= ($%d::timestamptz AT TIME ZONE 'UTC')::date", len(args))
	}
	return fmt.Sprintf(`SELECT DISTINCT %s FROM msg_dispatch_job_values_seen
	                     WHERE %s <> ''%s ORDER BY 1 LIMIT $1`, column, column, scope), args
}

// ResolvePayload makes j.Payload the job's payload when the read left it out:
// a job of the new shape whose payload was offloaded is read from the payload
// store (through its cache). A legacy job, or one whose payload row held the
// bytes, is left as it is and nothing is called. Used by the callers that
// need one job's bytes: delivery, the delivery plan, the payload edit.
//
// The error wraps the payload store's sentinels, which a caller branches on
// with errors.Is: payloadstore.ErrMissing (the payload row or object is gone,
// or does not match its reference; never retried), ErrStoreUnavailable
// (retryable) and ErrStoreNotConfigured (a reference with no store).
func (r *Repository) ResolvePayload(ctx context.Context, j *DispatchJob) error {
	if !j.payloadUnread() {
		return nil
	}
	b, err := payloadstore.ResolveWith(ctx, r.payloads, *j.StoredPayload)
	if err != nil {
		return fmt.Errorf("dispatch job %s: %w", j.ID, err)
	}
	s := string(b)
	j.Payload = &s
	return nil
}

// ResolvePayloadForView is ResolvePayload for a read of one job that returns
// it (a detail route, the console's job drawer): when the payload cannot be
// produced the job is still shown, with PayloadUnavailable set and Payload
// nil, and the failure is logged at error (never the payload).
func (r *Repository) ResolvePayloadForView(ctx context.Context, j *DispatchJob) {
	if err := r.ResolvePayload(ctx, j); err != nil {
		j.PayloadUnavailable = true
		slog.ErrorContext(ctx, "dispatch job payload unavailable", "dispatch_job_id", j.ID,
			"payload_id", j.StoredPayload.ID, "err", err)
	}
}

// Lifecycle returns the dispatch-job lifecycle bound to this repository's
// pool: the one owner of msg_dispatch_jobs.status. Everything below that
// writes a job delegates to it; callers holding a transaction use
// Lifecycle().In(tx).
func (r *Repository) Lifecycle() *Lifecycle { return r.lc }

// InsertBatch creates jobs as PENDING (API ingest). A job whose (id,
// created_at) already exists is skipped. A job given a NewPayload by
// PreparePayloads is written in the new shape, with its payload row.
func (r *Repository) InsertBatch(ctx context.Context, jobs []DispatchJob) error {
	_, err := r.lc.CreateBatch(ctx, jobs)
	return err
}

// WritesPayloadTable reports whether job payloads are written as msg_payloads
// rows (the payload service's switch, FC_PAYLOAD_TABLE_WRITES). False when
// the repository has no payload service.
func (r *Repository) WritesPayloadTable() bool { return r.payloads.TableWrites() }

// MaxPayloadBytes is the largest payload the payload service accepts
// (payloadstore.Service.MaxPayloadBytes; payloadstore.DefaultInlineMaxBytes
// with no service).
func (r *Repository) MaxPayloadBytes() int { return r.payloads.MaxPayloadBytes() }

// PreparePayloads readies the payload of each job for the payload table, when
// it is written (WritesPayloadTable; otherwise nothing is done and every
// error is nil): each job with a payload gets a NewPayload, prepared by the
// payload service under the job's created_at (set to now when it has none)
// for the job's client, offloaded above the threshold. A job with no payload
// gets none and is written with neither payload nor payload_id, as before.
//
// It returns, in the order of jobs, why a job's payload cannot be stored: an
// error wrapping payloadstore.ErrTooLarge or payloadstore.ErrNotText
// (permanent) or payloadstore.ErrStoreUnavailable (retryable); nil for a job
// that is ready. It writes the payload store, so call it before any
// transaction opens, never inside one; the rows are inserted with the jobs by
// InsertBatch, InsertBatchKeyed or Lifecycle.CreateBatch, inside or outside
// a transaction. A prepared job that is then not created (an idempotency key
// already held) leaves at most an unreferenced segment, which expires with
// the store.
func (r *Repository) PreparePayloads(ctx context.Context, jobs []DispatchJob) []error {
	errs := make([]error, len(jobs))
	if !r.WritesPayloadTable() {
		return errs
	}
	now := time.Now().UTC()
	var items []payloadstore.Item
	var at []int
	for i := range jobs {
		j := &jobs[i]
		if j.Payload == nil {
			continue
		}
		if j.CreatedAt.IsZero() {
			j.CreatedAt = now
		}
		client := ""
		if j.ClientID != nil {
			client = *j.ClientID
		}
		items = append(items, payloadstore.Item{ClientID: client, CreatedAt: j.CreatedAt, Data: []byte(*j.Payload)})
		at = append(at, i)
	}
	if len(items) == 0 {
		return errs
	}
	for k, p := range r.payloads.Prepare(ctx, items) {
		i := at[k]
		if p.Err != nil {
			errs[i] = fmt.Errorf("dispatch job %s payload: %w", jobs[i].ID, p.Err)
			continue
		}
		row := p.Row
		jobs[i].NewPayload = &row
	}
	return errs
}

// The status-flip methods all take the job's createdAt alongside its id:
// msg_dispatch_jobs is partitioned by created_at, and the extra equality
// lets the planner prune to the row's own partition instead of probing all
// of them. Callers have the loaded job in hand, so it's free.

// ClaimForDelivery atomically claims a job for one delivery attempt. It
// reports whether this caller won the claim; false means another delivery of
// this job is already in flight (or the job finished), and the caller must not
// call the subscriber.
func (r *Repository) ClaimForDelivery(ctx context.Context, id string, createdAt time.Time) (bool, error) {
	return r.lc.ClaimForDelivery(ctx, id, createdAt)
}

// ReclaimStaleDelivery takes over a delivery whose attempt died (the process
// was killed mid-delivery, so the job stayed PROCESSING with no outcome): it
// re-stamps the claim time, only when the current claim was made before
// claimedBefore. Reports whether this caller won.
func (r *Repository) ReclaimStaleDelivery(ctx context.Context, id string, createdAt, claimedBefore time.Time) (bool, error) {
	return r.lc.ReclaimStaleDelivery(ctx, id, createdAt, claimedBefore)
}

// MarkCompleted records a successful delivery (live -> COMPLETED). A job that
// is already settled is left alone (counted as a refused transition).
func (r *Repository) MarkCompleted(ctx context.Context, id string, createdAt time.Time, durationMillis int64) error {
	_, err := r.lc.Complete(ctx, id, createdAt, durationMillis)
	return err
}

// MarkFailed records a terminal failure (live -> FAILED), stamping last_error.
func (r *Repository) MarkFailed(ctx context.Context, id string, createdAt time.Time, lastError *string, durationMillis int64) error {
	_, err := r.lc.Fail(ctx, id, createdAt, lastError, durationMillis)
	return err
}

// ScheduleRetry bumps attempt_count, stamps last_error and scheduled_for and
// returns a live job to PENDING for the poller.
func (r *Repository) ScheduleRetry(ctx context.Context, id string, createdAt time.Time, scheduledFor time.Time, lastError *string) error {
	_, err := r.lc.Retry(ctx, id, createdAt, scheduledFor, lastError)
	return err
}

// Reschedule defers a live job back to PENDING at scheduledFor WITHOUT bumping
// attempt_count (cooperative back-pressure: ack=false, HTTP 429).
func (r *Repository) Reschedule(ctx context.Context, id string, createdAt time.Time, scheduledFor time.Time) error {
	_, err := r.lc.Defer(ctx, id, createdAt, scheduledFor)
	return err
}

// Hold puts a job back to PENDING because an earlier job of its
// BLOCK_ON_ERROR group is holding the group.
func (r *Repository) Hold(ctx context.Context, id string, createdAt time.Time, scheduledFor time.Time) error {
	_, err := r.lc.Hold(ctx, id, createdAt, scheduledFor)
	return err
}

// Expire settles a live job the delivery callback reached after its
// expires_at (live -> EXPIRED), recording reason in last_error. Nothing is
// delivered and no attempt is counted.
func (r *Repository) Expire(ctx context.Context, id string, createdAt time.Time, reason string) error {
	_, err := r.lc.Expire(ctx, id, createdAt, reason)
	return err
}

// MarkFailedUndelivered settles a live job FAILED without delivering it,
// recording reason in last_error; no attempt is counted (see
// Lifecycle.FailUndelivered). The delivery callback ends a job whose payload
// is missing this way (PAYLOAD_MISSING).
func (r *Repository) MarkFailedUndelivered(ctx context.Context, id string, createdAt time.Time, reason string) error {
	_, err := r.lc.FailUndelivered(ctx, id, createdAt, reason)
	return err
}

// AwaitNotBefore stamps updated_at on a QUEUED job whose delivery was handed
// back to the router until its not_before (see Lifecycle.AwaitNotBefore).
func (r *Repository) AwaitNotBefore(ctx context.Context, id string, createdAt time.Time) error {
	_, err := r.lc.AwaitNotBefore(ctx, id, createdAt)
	return err
}

// EventMessageGroup reads the message group of the event a fan-out job was
// raised from. The job's created_at is its event's (fan-out copies it), so the
// lookup is by the event's full primary key. Nil when the event has no group
// or is gone (its partition dropped).
func (r *Repository) EventMessageGroup(ctx context.Context, eventID string, createdAt time.Time) (*string, error) {
	var group *string
	err := r.pool.QueryRow(ctx,
		`SELECT message_group FROM msg_events WHERE id = $1 AND created_at = $2`, eventID, createdAt).Scan(&group)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return group, err
}

// GroupHeldBefore reports whether an EARLIER job in the message group is
// holding it up — failed, or sitting out a retry backoff (see group_hold.go). It
// is the delivery-time half of the scheduler's claim-time hold-back: the poller
// stops QUEUEING a group's jobs once one is held, but messages already on the
// queue at that moment still arrive here and would deliver past it.
//
// "Earlier" is positional — the (sequence, created_at, id) the poller claims
// by. Asking merely whether the group contains a held job would also catch the
// held job itself the moment it became deliverable again, and the group would
// never move.
func (r *Repository) GroupHeldBefore(ctx context.Context, group string, sequence int32, createdAt time.Time, id string) (bool, error) {
	var held bool
	err := r.pool.QueryRow(ctx, GroupHeldBeforeSQL, GroupHoldingStatuses, group, sequence, createdAt, id).Scan(&held)
	return held, err
}

// FindByIDs batch-loads jobs by id from the write table (full envelope,
// including payload/metadata). Used by the ResendDispatchJobs operation to
// reload the aggregates it commits via usecaseop.SaveAll. Ids that don't
// exist are silently omitted — mirrors the pre-envelope bare-UPDATE
// Requeue's behaviour of no-op'ing on unknown ids. In id order. A job of the
// new shape carries the payload its payload row holds in the database; an
// offloaded one is not read (the callers act on the rows, not the payload).
func (r *Repository) FindByIDs(ctx context.Context, ids []string) ([]DispatchJob, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := r.q.DispatchJobFindByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	// A corrupted kind/status/retry_strategy on any one row fails the WHOLE
	// list read (X-06: "a list containing the row fails too") rather than
	// silently skipping or coercing that row.
	out := make([]DispatchJob, 0, len(rows))
	for _, row := range rows {
		j, err := findByIDsRowToJob(row)
		if err != nil {
			return nil, err
		}
		out = append(out, *j)
	}
	return out, nil
}

// SettleAcked is the router->platform settled-message hook's repo call (see
// the settled package): resets the given ids to PENDING and records reason in
// last_error, scoped to QUEUED/PROCESSING. Returns the ids actually reset.
func (r *Repository) SettleAcked(ctx context.Context, ids []string, reason string) ([]string, error) {
	return r.lc.SettleAcked(ctx, ids, reason)
}

// RecordAttempt inserts a row into msg_dispatch_job_attempts —
// generates an untyped TSID for the row id and
// derives the `status` column from the entity's Success bool
// (SUCCESS / FAILURE).
func (r *Repository) RecordAttempt(ctx context.Context, jobID string, a *Attempt) error {
	return r.q.DispatchJobAttemptInsert(ctx, attemptInsertParams(jobID, a))
}

// RecordingAttempt returns a view of the repository whose ONE status write
// (MarkCompleted, MarkFailed, ScheduleRetry, Reschedule) also records the
// attempt, as RecordAttempt would, in the same round trip and transaction
// (Lifecycle.Alongside). When the server rejects that combined write, the
// attempt and the status are written separately, the attempt best-effort.
//
// Single use: every status write through the view inserts the attempt again.
func (r *Repository) RecordingAttempt(jobID string, a *Attempt) *Repository {
	sql, args := attemptInsertStatement(attemptInsertParams(jobID, a))
	view := *r
	view.lc = r.lc.Alongside("delivery attempt", sql, args...)
	return &view
}

// attemptInsertStatement is the statement and arguments the generated
// DispatchJobAttemptInsert sends for p, taken from the generated query itself
// so the INSERT text lives in one place.
func attemptInsertStatement(p dbq.DispatchJobAttemptInsertParams) (string, []any) {
	var c statementCapture
	err := dbq.New(&c).DispatchJobAttemptInsert(context.Background(), p)
	if err != nil || c.execs != 1 {
		panic(fmt.Sprintf("dispatchjob: capturing the attempt insert: %d statements, err %v", c.execs, err))
	}
	return c.sql, c.args
}

// statementCapture is a dbq.DBTX that records the statement a generated :exec
// query sends instead of running it. Query and QueryRow are not expected (the
// attempt insert is an :exec) and panic.
type statementCapture struct {
	sql   string
	args  []any
	execs int
}

func (c *statementCapture) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	c.sql, c.args = sql, args
	c.execs++
	return pgconn.CommandTag{}, nil
}

func (c *statementCapture) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	panic("dispatchjob: statementCapture records :exec queries only; Query called with " + sql)
}

func (c *statementCapture) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	panic("dispatchjob: statementCapture records :exec queries only; QueryRow called with " + sql)
}

// attemptInsertParams is the msg_dispatch_job_attempts row for a: a fresh
// untyped TSID for its id, and the status column derived from a.Success.
func attemptInsertParams(jobID string, a *Attempt) dbq.DispatchJobAttemptInsertParams {
	status := "FAILURE"
	if a.Success {
		status = "SUCCESS"
	}
	var responseCode *int32
	if a.ResponseCode != nil {
		v := int32(*a.ResponseCode)
		responseCode = &v
	}
	var errType *string
	if a.ErrorType != nil {
		v := string(*a.ErrorType)
		errType = &v
	}
	var requestInfo json.RawMessage
	if a.Request != nil {
		requestInfo, _ = json.Marshal(a.Request)
	}
	return dbq.DispatchJobAttemptInsertParams{
		ID:             tsid.GenerateUntyped(),
		DispatchJobID:  jobID,
		AttemptNumber:  &a.AttemptNumber,
		Status:         &status,
		ResponseCode:   responseCode,
		ResponseBody:   a.ResponseBody,
		ErrorMessage:   a.ErrorMessage,
		ErrorType:      errType,
		DurationMillis: a.DurationMillis,
		AttemptedAt:    &a.AttemptedAt,
		CompletedAt:    a.CompletedAt,
		CreatedAt:      time.Now().UTC(),
		RequestInfo:    requestInfo,
	}
}

// AttemptsByJob returns all attempts for a job, oldest first. The DB
// stores `status` (SUCCESS / FAILURE); entity exposes the derived
// Success bool to match the wire shape.
//
// A corrupted error_type on any one attempt fails the WHOLE list read
// (X-06: "a list containing the row fails too") rather than silently
// coercing it to UNKNOWN. The row carries no id of its own (see
// DispatchJobAttemptsByJobRow), so the job id + attempt number identify
// it in the log/error instead.
func (r *Repository) AttemptsByJob(ctx context.Context, jobID string) ([]Attempt, error) {
	rows, err := r.q.DispatchJobAttemptsByJob(ctx, jobID)
	if err != nil {
		return nil, err
	}
	out := make([]Attempt, 0, len(rows))
	for _, row := range rows {
		a := Attempt{
			CompletedAt:    row.CompletedAt,
			DurationMillis: row.DurationMillis,
			ResponseBody:   row.ResponseBody,
			ErrorMessage:   row.ErrorMessage,
		}
		if len(row.RequestInfo) > 0 {
			var req RequestSummary
			if err := json.Unmarshal(row.RequestInfo, &req); err == nil {
				a.Request = &req
			}
		}
		if row.AttemptNumber != nil {
			a.AttemptNumber = *row.AttemptNumber
		}
		if row.AttemptedAt != nil {
			a.AttemptedAt = *row.AttemptedAt
		}
		if row.ResponseCode != nil {
			v := int(*row.ResponseCode)
			a.ResponseCode = &v
		}
		if row.Status != nil {
			a.Success = *row.Status == "SUCCESS"
		}
		if row.ErrorType != nil {
			et, ok := ParseErrorType(*row.ErrorType)
			if !ok {
				var attemptNumber int32
				if row.AttemptNumber != nil {
					attemptNumber = *row.AttemptNumber
				}
				slog.Error("dispatch job attempt row has unrecognised error type",
					"dispatch_job_id", jobID, "attempt_number", attemptNumber, "error_type", *row.ErrorType)
				return nil, usecase.Internal("CORRUPT_DISPATCH_JOB_ATTEMPT_ERROR_TYPE",
					fmt.Sprintf("dispatch job %s attempt has an unrecognised error type", jobID), nil)
			}
			a.ErrorType = &et
		}
		out = append(out, a)
	}
	return out, nil
}

// ── row → entity adapters ──────────────────────────────────────────────

func findByIDRowToJob(r dbq.DispatchJobFindByIDRow) (*DispatchJob, error) {
	return rowToJob(rawRow{
		ID: r.ID, ExternalID: r.ExternalID, Source: r.Source, Kind: r.Kind,
		Code: r.Code, Subject: r.Subject, EventID: r.EventID,
		CorrelationID: r.CorrelationID, Metadata: r.Metadata,
		TargetUrl: r.TargetUrl, Protocol: r.Protocol, Payload: r.Payload,
		PayloadContentType: r.PayloadContentType, DataOnly: r.DataOnly,
		ServiceAccountID: r.ServiceAccountID, ClientID: ids.StringPtr(r.ClientID),
		SubscriptionID: r.SubscriptionID, Mode: r.Mode,
		DispatchPoolID: r.DispatchPoolID, MessageGroup: r.MessageGroup,
		Sequence: r.Sequence, TimeoutSeconds: r.TimeoutSeconds,
		SchemaID: r.SchemaID, Status: r.Status, MaxRetries: r.MaxRetries,
		RetryStrategy: r.RetryStrategy, ScheduledFor: r.ScheduledFor,
		ExpiresAt: r.ExpiresAt, AttemptCount: r.AttemptCount,
		LastAttemptAt: r.LastAttemptAt, CompletedAt: r.CompletedAt,
		DurationMillis: r.DurationMillis, LastError: r.LastError,
		IdempotencyKey: r.IdempotencyKey, Queue: r.Queue, Descriptor: r.Descriptor,
		ConnectionID: r.ConnectionID,
		NotBefore:    r.NotBefore,
		CreatedAt:    r.CreatedAt, UpdatedAt: r.UpdatedAt,
		StoredPayload: payloadstore.FromJoin(r.PayloadID, r.PayloadData, r.PayloadRef, r.PayloadSize),
	})
}

// findByIDsRowToJob adapts DispatchJobFindByIDsRow — column-for-column
// identical to DispatchJobFindByIDRow, but sqlc mints a distinct Go type per
// query — onto the same rawRow mapper.
func findByIDsRowToJob(r dbq.DispatchJobFindByIDsRow) (*DispatchJob, error) {
	return findByIDRowToJob(dbq.DispatchJobFindByIDRow(r))
}

// readRow is the slim msg_dispatch_jobs_read column set scanned by the
// filtered list + by-event reads (see readSelect). db tags match the
// projection's columns so pgx.RowToStructByName can map them. Payload /
// metadata / schema_id / content-type / data_only are intentionally absent —
// the projection drops them and the DispatchJobRead wire shape doesn't carry
// them.
type readRow struct {
	ID               string          `db:"id"`
	ExternalID       *string         `db:"external_id"`
	Source           *string         `db:"source"`
	Kind             string          `db:"kind"`
	Code             string          `db:"code"`
	Subject          *string         `db:"subject"`
	EventID          *string         `db:"event_id"`
	CorrelationID    *string         `db:"correlation_id"`
	TargetUrl        string          `db:"target_url"`
	Protocol         string          `db:"protocol"`
	ServiceAccountID *string         `db:"service_account_id"`
	ClientID         *string         `db:"client_id"`
	SubscriptionID   *string         `db:"subscription_id"`
	Mode             string          `db:"mode"`
	DispatchPoolID   *string         `db:"dispatch_pool_id"`
	MessageGroup     *string         `db:"message_group"`
	Sequence         int32           `db:"sequence"`
	TimeoutSeconds   int32           `db:"timeout_seconds"`
	Status           string          `db:"status"`
	MaxRetries       int32           `db:"max_retries"`
	RetryStrategy    *string         `db:"retry_strategy"`
	ScheduledFor     *time.Time      `db:"scheduled_for"`
	ExpiresAt        *time.Time      `db:"expires_at"`
	AttemptCount     int32           `db:"attempt_count"`
	LastAttemptAt    *time.Time      `db:"last_attempt_at"`
	CompletedAt      *time.Time      `db:"completed_at"`
	DurationMillis   *int64          `db:"duration_millis"`
	LastError        *string         `db:"last_error"`
	IdempotencyKey   *string         `db:"idempotency_key"`
	Descriptor       *string         `db:"descriptor"`
	Metadata         json.RawMessage `db:"metadata"`
	CreatedAt        time.Time       `db:"created_at"`
	UpdatedAt        time.Time       `db:"updated_at"`
}

func readRowToJob(r readRow) (*DispatchJob, error) {
	return rowToJob(rawRow{
		Descriptor: r.Descriptor, Metadata: r.Metadata,
		ID: r.ID, ExternalID: r.ExternalID, Source: r.Source, Kind: r.Kind,
		Code: r.Code, Subject: r.Subject, EventID: r.EventID,
		CorrelationID: r.CorrelationID,
		TargetUrl:     r.TargetUrl, Protocol: r.Protocol,
		ServiceAccountID: r.ServiceAccountID, ClientID: r.ClientID,
		SubscriptionID: r.SubscriptionID, Mode: r.Mode,
		DispatchPoolID: r.DispatchPoolID, MessageGroup: r.MessageGroup,
		Sequence: r.Sequence, TimeoutSeconds: r.TimeoutSeconds,
		Status: r.Status, MaxRetries: r.MaxRetries,
		RetryStrategy: r.RetryStrategy, ScheduledFor: r.ScheduledFor,
		ExpiresAt: r.ExpiresAt, AttemptCount: r.AttemptCount,
		LastAttemptAt: r.LastAttemptAt, CompletedAt: r.CompletedAt,
		DurationMillis: r.DurationMillis, LastError: r.LastError,
		IdempotencyKey: r.IdempotencyKey, CreatedAt: r.CreatedAt,
		UpdatedAt: r.UpdatedAt,
		// Payload / SchemaID / PayloadContentType / DataOnly absent.
	})
}

// rawRow is the union of every sqlc-generated row's field set — lets the
// small adapters above forward to a single canonical mapper.
type rawRow struct {
	ID                 string
	ExternalID         *string
	Source             *string
	Kind               string
	Code               string
	Subject            *string
	EventID            *string
	CorrelationID      *string
	Metadata           json.RawMessage
	TargetUrl          string
	Protocol           string
	Payload            *string
	PayloadContentType *string
	DataOnly           bool
	ServiceAccountID   *string
	ClientID           *string
	SubscriptionID     *string
	Mode               string
	DispatchPoolID     *string
	MessageGroup       *string
	Sequence           int32
	TimeoutSeconds     int32
	SchemaID           *string
	Status             string
	MaxRetries         int32
	RetryStrategy      *string
	ScheduledFor       *time.Time
	ExpiresAt          *time.Time
	AttemptCount       int32
	LastAttemptAt      *time.Time
	CompletedAt        *time.Time
	DurationMillis     *int64
	LastError          *string
	IdempotencyKey     *string
	Queue              *string
	Descriptor         *string
	ConnectionID       *string
	NotBefore          *time.Time
	CreatedAt          time.Time
	UpdatedAt          time.Time
	// StoredPayload is the job's payload row when it has a payload_id (the
	// new shape); nil for a legacy row, whose payload is Payload.
	StoredPayload *payloadstore.Stored
}

// rowToJob hydrates the entity from its row. A kind, status, or
// retry_strategy value that isn't one of the known constants (junk written
// before write-boundary validation existed, or a hand-edited row) is a
// loud read error — never round-tripped as-is and never coerced to a
// default, per the X-06 ruling. The row id is logged so the bad row can be
// found and fixed without a debugger.
//
// Mode stays lenient (common.ParseDispatchMode, ruled X-01) — deliberately
// not converted here.
func rowToJob(r rawRow) (*DispatchJob, error) {
	kind, ok := ParseKind(r.Kind)
	if !ok {
		slog.Error("dispatch job row has unrecognised kind", "id", r.ID, "kind", r.Kind)
		return nil, usecase.Internal("CORRUPT_DISPATCH_JOB_KIND",
			fmt.Sprintf("dispatch job %s has an unrecognised kind", r.ID), nil)
	}
	status, ok := common.ParseDispatchStatus(r.Status)
	if !ok {
		slog.Error("dispatch job row has unrecognised status", "id", r.ID, "status", r.Status)
		return nil, usecase.Internal("CORRUPT_DISPATCH_JOB_STATUS",
			fmt.Sprintf("dispatch job %s has an unrecognised status", r.ID), nil)
	}
	j := &DispatchJob{
		ID:               r.ID,
		ExternalID:       r.ExternalID,
		Kind:             kind,
		Code:             r.Code,
		Source:           r.Source,
		Subject:          r.Subject,
		TargetURL:        r.TargetUrl,
		Protocol:         ProtocolHTTPWebhook,
		Payload:          r.Payload,
		StoredPayload:    r.StoredPayload,
		DataOnly:         r.DataOnly,
		EventID:          r.EventID,
		CorrelationID:    r.CorrelationID,
		ClientID:         r.ClientID,
		SubscriptionID:   r.SubscriptionID,
		ServiceAccountID: r.ServiceAccountID,
		DispatchPoolID:   r.DispatchPoolID,
		MessageGroup:     r.MessageGroup,
		Mode:             common.ParseDispatchMode(r.Mode),
		Sequence:         r.Sequence,
		TimeoutSeconds:   uint32(r.TimeoutSeconds),
		SchemaID:         r.SchemaID,
		MaxRetries:       uint32(r.MaxRetries),
		Status:           status,
		AttemptCount:     r.AttemptCount,
		LastError:        r.LastError,
		IdempotencyKey:   r.IdempotencyKey,
		Queue:            r.Queue,
		Descriptor:       r.Descriptor,
		ConnectionID:     r.ConnectionID,
		NotBefore:        r.NotBefore,
		CreatedAt:        r.CreatedAt,
		UpdatedAt:        r.UpdatedAt,
		ScheduledFor:     r.ScheduledFor,
		ExpiresAt:        r.ExpiresAt,
		LastAttemptAt:    r.LastAttemptAt,
		CompletedAt:      r.CompletedAt,
		DurationMillis:   r.DurationMillis,
	}
	// A job of the new shape has its payload in its payload row, whatever
	// the payload column holds (NULL for such a row): the payload held in the
	// database is taken from there, an offloaded one is left for
	// ResolvePayload.
	if r.StoredPayload != nil {
		j.Payload = r.StoredPayload.Data
	}
	if r.PayloadContentType != nil {
		j.PayloadContentType = *r.PayloadContentType
	} else {
		j.PayloadContentType = "application/json"
	}
	if r.RetryStrategy != nil {
		retry, ok := ParseRetryStrategy(*r.RetryStrategy)
		if !ok {
			slog.Error("dispatch job row has unrecognised retry strategy",
				"id", r.ID, "retry_strategy", *r.RetryStrategy)
			return nil, usecase.Internal("CORRUPT_DISPATCH_JOB_RETRY_STRATEGY",
				fmt.Sprintf("dispatch job %s has an unrecognised retry strategy", r.ID), nil)
		}
		j.RetryStrategy = retry
	} else {
		j.RetryStrategy = RetryExponentialBackoff
	}
	if len(r.Metadata) > 0 {
		_ = json.Unmarshal(r.Metadata, &j.Metadata)
	}
	_ = r.Protocol // single protocol today
	return j, nil
}

// metadataOrEmpty returns an empty slice for nil so the JSONB column
// stores `[]` (matches the column
// `DEFAULT '[]'::jsonb`).
func metadataOrEmpty(m []Metadata) []Metadata {
	if m == nil {
		return []Metadata{}
	}
	return m
}
