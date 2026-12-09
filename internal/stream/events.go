package stream

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/searchkey"
)

// EventProjection denormalizes msg_events into msg_events_read.
//
// Unprojected events have `projected_at IS NULL`; on success we INSERT
// into the read model and stamp `projected_at = NOW()` atomically.
// Multiple replicas can run safely because the claim uses FOR UPDATE
// SKIP LOCKED.
type EventProjection struct {
	pool *pgxpool.Pool
	// keys is the declared searchable keys the projection indexes into
	// msg_event_search_keys; nil indexes none.
	keys *searchkey.Cache
}

// NewEventProjection wires the projection.
func NewEventProjection(pool *pgxpool.Pool) *EventProjection {
	return &EventProjection{pool: pool}
}

// UseSearchKeys gives the projection the declared searchable keys it indexes
// (migration 180). Called once at startup, before the projector runs; returns p.
func (p *EventProjection) UseSearchKeys(c *searchkey.Cache) *EventProjection {
	p.keys = c
	return p
}

// Projector returns the configured Projector ready to Run.
func (p *EventProjection) Projector(cfg ProjectorConfig) *Projector {
	return &Projector{
		Name: "event_projection",
		Pool: p.pool,
		Cfg:  cfg,
		Step: p.step,
	}
}

// eventTypesSeenSQL records the (type, client) pairs of a batch of events
// ($1: their ids; $2 and $3: their created_at range, so the partitioned table
// prunes) in msg_event_types_seen with the day of the pair's newest event in
// the batch (UTC).
//
// A pair already recorded for that day or a later one is left out of the
// INSERT (the NOT EXISTS), so the steady state is a primary-key probe per pair
// and no write, no row lock and no WAL: ON CONFLICT DO UPDATE alone would lock
// the row on every batch and make the replicas queue on it. The conflict arm
// is for two replicas recording the same pair at once and for a new day; it
// only ever moves the day forward. The pairs go in in key order, so two
// replicas recording several new pairs take their locks in the same order.
const eventTypesSeenSQL = `
	INSERT INTO msg_event_types_seen (type, client_id, last_seen_on)
	SELECT b.type, b.client_id, b.seen_on
	  FROM (SELECT e.type, COALESCE(e.client_id, '') AS client_id,
	               (max(e.created_at) AT TIME ZONE 'UTC')::date AS seen_on
	          FROM msg_events e
	         WHERE e.id = ANY($1)
	           AND e.created_at >= $2 AND e.created_at <= $3
	         GROUP BY 1, 2) b
	 WHERE NOT EXISTS (SELECT 1 FROM msg_event_types_seen s
	                    WHERE s.type = b.type AND s.client_id = b.client_id
	                      AND s.last_seen_on >= b.seen_on)
	 ORDER BY b.type, b.client_id
	ON CONFLICT (type, client_id) DO UPDATE
	   SET last_seen_on = GREATEST(msg_event_types_seen.last_seen_on, EXCLUDED.last_seen_on)`

// eventKeysSQL indexes the declared keys of a batch of events into
// msg_event_search_keys: one row per distinct (event, declared key, value) of the
// events' context_data. $1: the event ids, $2 and $3: the declared
// (application, key) pairs as two parallel arrays, joined to each event's
// application (the first segment of its type); $4 and $5: the batch's created_at
// range, so the partitioned table prunes. A value of 0 or more than 200
// characters is not indexed. context_data that is not an array, and an element
// that is not an object, yield nothing.
const eventKeysSQL = `
	INSERT INTO msg_event_search_keys (client_id, key, value, created_at, event_id)
	SELECT DISTINCT COALESCE(e.client_id, ''), d.key, t.el ->> 'value', e.created_at, e.id
	  FROM msg_events e
	 CROSS JOIN LATERAL jsonb_array_elements(
	       CASE WHEN jsonb_typeof(e.context_data) = 'array' THEN e.context_data ELSE '[]'::jsonb END) AS t(el)
	  JOIN unnest($2::text[], $3::text[]) AS d(application, key)
	    ON d.application = split_part(e.type, ':', 1) AND d.key = t.el ->> 'key'
	 WHERE e.id = ANY($1)
	   AND e.created_at >= $4 AND e.created_at <= $5
	   AND char_length(t.el ->> 'value') BETWEEN 1 AND 200`

// declaredFor returns the declared (application, key) pairs, as two parallel
// slices, of the applications in apps; both nil when none of them declares a
// key, in which case the caller runs no statement at all.
func declaredFor(declared searchkey.Declared, apps map[string]struct{}) (applications, keys []string) {
	for app := range apps {
		for key := range declared[app] {
			applications = append(applications, app)
			keys = append(keys, key)
		}
	}
	return applications, keys
}

func (p *EventProjection) step(ctx context.Context, batchSize int) (int, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// 1) Claim a batch of unprojected events. `msg_events` is partitioned
	//    on (id, created_at) so the claim carries both columns.
	rows, err := tx.Query(ctx,
		`SELECT id, created_at, split_part(type, ':', 1) FROM msg_events
		 WHERE projected_at IS NULL
		 ORDER BY created_at
		 LIMIT $1
		 FOR UPDATE SKIP LOCKED`, batchSize)
	if err != nil {
		return 0, fmt.Errorf("claim: %w", err)
	}
	// The claimed events' ids, their created_at range (every follow-up
	// statement filters on it, so the created_at-partitioned table prunes to the
	// partitions the batch spans instead of probing all of them on
	// `id = ANY(...)`) and their applications (which declared keys apply to the
	// batch).
	var ids []string
	var minCreated, maxCreated time.Time
	apps := map[string]struct{}{}
	for rows.Next() {
		var id, app string
		var createdAt time.Time
		if err := rows.Scan(&id, &createdAt, &app); err != nil {
			rows.Close()
			return 0, err
		}
		if len(ids) == 0 || createdAt.Before(minCreated) {
			minCreated = createdAt
		}
		if len(ids) == 0 || createdAt.After(maxCreated) {
			maxCreated = createdAt
		}
		apps[app] = struct{}{}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("claim: %w", err)
	}
	if len(ids) == 0 {
		return 0, nil
	}

	// 2) Insert into msg_events_read. Application/subdomain/aggregate
	//    are derived from the event type ("application:subdomain:aggregate:verb").
	//    The payload by the event row's own shape
	//    (docs/payload-offload-design.md, section 3.1): an event with a
	//    payload_id is copied with that payload_id and no data; one without
	//    keeps its data, as text, as before.
	if _, err := tx.Exec(ctx,
		`INSERT INTO msg_events_read
		     (id, spec_version, type, source, subject, time, data,
		      correlation_id, causation_id, deduplication_id, message_group,
		      client_id, application, subdomain, aggregate, created_at, projected_at,
		      payload_id)
		 SELECT e.id, e.spec_version, e.type, e.source, e.subject, e.time,
		        CASE WHEN e.payload_id IS NULL THEN e.data::text END,
		        e.correlation_id, e.causation_id, e.deduplication_id, e.message_group,
		        e.client_id,
		        split_part(e.type, ':', 1),
		        NULLIF(split_part(e.type, ':', 2), ''),
		        NULLIF(split_part(e.type, ':', 3), ''),
		        -- Preserve the SOURCE created_at (the (id, created_at) partition
		        -- key) so read rows land in the same time partition as their
		        -- source events and age out with them. Was defaulting to the
		        -- projection time (NOW()). Matches the legacy event projection.
		        e.created_at,
		        NOW(),
		        e.payload_id
		   FROM msg_events e
		  WHERE e.id = ANY($1)
		    AND e.created_at >= $2 AND e.created_at <= $3
		 ON CONFLICT (id, created_at) DO NOTHING`, ids, minCreated, maxCreated); err != nil {
		return 0, fmt.Errorf("insert read: %w", err)
	}

	// 2b) Record the batch's (type, client) pairs in msg_event_types_seen,
	//     the lookup the event lists' filter options read (migration 177).
	if _, err := tx.Exec(ctx, eventTypesSeenSQL, ids, minCreated, maxCreated); err != nil {
		return 0, fmt.Errorf("record types seen: %w", err)
	}

	// 2c) Index the declared searchable keys of the batch's events
	//     (migration 180), in one statement. A batch whose applications declare
	//     no key runs none.
	if keyApps, keyNames := declaredFor(p.keys.Declared(), apps); len(keyNames) > 0 {
		if _, err := tx.Exec(ctx, eventKeysSQL, ids, keyApps, keyNames, minCreated, maxCreated); err != nil {
			return 0, fmt.Errorf("index event keys: %w", err)
		}
	}

	// 3) Stamp projected_at on the source rows.
	if _, err := tx.Exec(ctx,
		`UPDATE msg_events SET projected_at = NOW()
		  WHERE id = ANY($1) AND created_at >= $2 AND created_at <= $3`, ids, minCreated, maxCreated); err != nil {
		return 0, fmt.Errorf("update projected_at: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit: %w", err)
	}
	return len(ids), nil
}
