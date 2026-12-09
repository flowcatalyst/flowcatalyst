package stream

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/searchkey"
)

// DispatchJobProjection denormalizes msg_dispatch_jobs into
// msg_dispatch_jobs_read.
//
// Picks up jobs that are new or changed since they were last projected
// (jobDirtySQL), upserts into the read model, and stamps the job's
// `projected_at` with the `updated_at` it projected.
// Application/subdomain/aggregate fields are derived from the dispatch job
// `code` (same `application:subdomain:aggregate:verb` shape as event types).
type DispatchJobProjection struct {
	pool *pgxpool.Pool
	// keys is the declared searchable keys the projection indexes into
	// msg_dispatch_job_search_keys; nil indexes none.
	keys *searchkey.Cache
}

// NewDispatchJobProjection wires the projection.
func NewDispatchJobProjection(pool *pgxpool.Pool) *DispatchJobProjection {
	return &DispatchJobProjection{pool: pool}
}

// UseSearchKeys gives the projection the declared searchable keys it indexes
// (migration 180). Called once at startup, before the projector runs; returns p.
func (p *DispatchJobProjection) UseSearchKeys(c *searchkey.Cache) *DispatchJobProjection {
	p.keys = c
	return p
}

// Projector returns the configured Projector ready to Run.
func (p *DispatchJobProjection) Projector(cfg ProjectorConfig) *Projector {
	return &Projector{
		Name: "dispatch_job_projection",
		Pool: p.pool,
		Cfg:  cfg,
		Step: p.step,
	}
}

// jobDirtySQL selects the jobs the read model does not yet show as they are:
// never projected, or written since. projected_at holds the updated_at of the
// version that was projected, so "written since" is "updated_at is no longer
// that value": a comparison of a job's updated_at with itself, on no clock.
//
// It used to be `updated_at > projected_at` with projected_at stamped NOW().
// Those are two clocks: a status change stamps updated_at from the application
// server's clock, taken before its UPDATE is sent, and the projection stamped
// the database's. A change that reached the row just after a projection (it
// waits on the projection's row lock) carried the earlier time, compared as
// older than the projection, and was never projected: the list showed
// PROCESSING for a job the write table had COMPLETED.
//
// Written verbatim in the claim query: it is the predicate of the partial index
// idx_msg_dispatch_jobs_dirty (migration 184), which holds only these jobs.
const jobDirtySQL = `projected_at IS NULL OR updated_at <> projected_at`

// jobKeysSQL indexes the declared keys of dispatch jobs into
// msg_dispatch_job_search_keys, from their metadata (an array of {key, value}). $1: the
// job ids, which the caller limits to jobs with no event on their first
// projection; $2 and $3: the declared (application, key) pairs, joined to each
// job's application (the first segment of its code, as the read row's
// application); $4 and $5: the jobs' created_at range, so the partitioned table
// prunes. One row per distinct (job, key, value); a value of 0 or more than 200
// characters is not indexed.
const jobKeysSQL = `
	INSERT INTO msg_dispatch_job_search_keys (client_id, key, value, created_at, job_id)
	SELECT DISTINCT COALESCE(j.client_id, ''), d.key, t.el ->> 'value', j.created_at, j.id
	  FROM msg_dispatch_jobs j
	 CROSS JOIN LATERAL jsonb_array_elements(
	       CASE WHEN jsonb_typeof(j.metadata) = 'array' THEN j.metadata ELSE '[]'::jsonb END) AS t(el)
	  JOIN unnest($2::text[], $3::text[]) AS d(application, key)
	    ON d.application = split_part(j.code, ':', 1) AND d.key = t.el ->> 'key'
	 WHERE j.id = ANY($1)
	   AND j.created_at >= $4 AND j.created_at <= $5
	   AND char_length(t.el ->> 'value') BETWEEN 1 AND 200`

// jobValuesSeenSQL records the (code, client, subscription, pool, kind)
// combinations of a batch of dispatch jobs ($1: their ids; $2 and $3: their
// created_at range, so the partitioned table prunes) in
// msg_dispatch_job_values_seen with the day of the combination's newest job in
// the batch (UTC), the lookup the dispatch job filter options read (migration
// 182).
//
// A combination already recorded for that day or a later one is left out of the
// INSERT (the NOT EXISTS), so the steady state (a job is projected again on every
// status change) is a primary-key probe per combination and no write, no row lock
// and no WAL: ON CONFLICT DO UPDATE alone would lock the row on every batch and
// make the replicas queue on it. The conflict arm is for two replicas recording
// the same combination at once and for a new day; it only ever moves the day
// forward. The combinations go in in key order, so two replicas recording several
// new combinations take their locks in the same order.
const jobValuesSeenSQL = `
	INSERT INTO msg_dispatch_job_values_seen (code, client_id, subscription_id, dispatch_pool_id, kind, last_seen_on)
	SELECT b.code, b.client_id, b.subscription_id, b.dispatch_pool_id, b.kind, b.seen_on
	  FROM (SELECT j.code, COALESCE(j.client_id, '') AS client_id,
	               COALESCE(j.subscription_id, '') AS subscription_id,
	               COALESCE(j.dispatch_pool_id, '') AS dispatch_pool_id, j.kind,
	               (max(j.created_at) AT TIME ZONE 'UTC')::date AS seen_on
	          FROM msg_dispatch_jobs j
	         WHERE j.id = ANY($1)
	           AND j.created_at >= $2 AND j.created_at <= $3
	         GROUP BY 1, 2, 3, 4, 5) b
	 WHERE NOT EXISTS (SELECT 1 FROM msg_dispatch_job_values_seen s
	                    WHERE s.code = b.code AND s.client_id = b.client_id
	                      AND s.subscription_id = b.subscription_id
	                      AND s.dispatch_pool_id = b.dispatch_pool_id AND s.kind = b.kind
	                      AND s.last_seen_on >= b.seen_on)
	 ORDER BY b.code, b.client_id, b.subscription_id, b.dispatch_pool_id, b.kind
	ON CONFLICT (code, client_id, subscription_id, dispatch_pool_id, kind) DO UPDATE
	   SET last_seen_on = GREATEST(msg_dispatch_job_values_seen.last_seen_on, EXCLUDED.last_seen_on)`

func (p *DispatchJobProjection) step(ctx context.Context, batchSize int) (int, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx,
		`SELECT id, created_at, projected_at IS NULL AND event_id IS NULL, split_part(code, ':', 1)
		 FROM msg_dispatch_jobs
		 WHERE `+jobDirtySQL+`
		 ORDER BY created_at
		 LIMIT $1
		 FOR UPDATE SKIP LOCKED`, batchSize)
	if err != nil {
		return 0, fmt.Errorf("claim: %w", err)
	}
	// Track the claimed rows' created_at range: the follow-up statements
	// filter on it so the created_at-partitioned table prunes to the
	// partitions actually spanned instead of touching all of them on
	// `id = ANY(...)`.
	//
	// keyIDs are the jobs whose declared keys are indexed: those with no event
	// (a job raised from an event is found through its event) on their first
	// projection (projected_at still NULL), so an updated job is not indexed
	// twice. keyApps are their applications.
	var ids, keyIDs []string
	keyApps := map[string]struct{}{}
	var minCreated, maxCreated time.Time
	for rows.Next() {
		var id, app string
		var createdAt time.Time
		var forKeys bool
		if err := rows.Scan(&id, &createdAt, &forKeys, &app); err != nil {
			rows.Close()
			return 0, err
		}
		if forKeys {
			keyIDs = append(keyIDs, id)
			keyApps[app] = struct{}{}
		}
		if len(ids) == 0 || createdAt.Before(minCreated) {
			minCreated = createdAt
		}
		if len(ids) == 0 || createdAt.After(maxCreated) {
			maxCreated = createdAt
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("claim: %w", err)
	}
	if len(ids) == 0 {
		return 0, nil
	}

	if _, err := tx.Exec(ctx,
		`INSERT INTO msg_dispatch_jobs_read (
		     id, external_id, source, kind, code, subject, event_id, correlation_id,
		     target_url, protocol, service_account_id, client_id, subscription_id,
		     mode, dispatch_pool_id, message_group, sequence, timeout_seconds,
		     status, max_retries, retry_strategy, scheduled_for, expires_at,
		     attempt_count, last_attempt_at, completed_at, duration_millis, last_error,
		     idempotency_key, is_completed, is_terminal,
		     application, subdomain, aggregate,
		     descriptor, metadata, connection_id,
		     created_at, updated_at, projected_at)
		 SELECT j.id, j.external_id, j.source, j.kind, j.code, j.subject,
		        j.event_id, j.correlation_id, j.target_url, j.protocol,
		        j.service_account_id, j.client_id, j.subscription_id,
		        j.mode, j.dispatch_pool_id, j.message_group,
		        j.sequence, j.timeout_seconds, j.status,
		        j.max_retries, j.retry_strategy,
		        j.scheduled_for, j.expires_at,
		        j.attempt_count, j.last_attempt_at, j.completed_at,
		        j.duration_millis, j.last_error, j.idempotency_key,
		        -- is_completed: the single success terminal (status == COMPLETED).
		        -- is_terminal: any non-retryable end state. Mirrors the legacy
		        -- DispatchStatus is_completed / is_terminal() split — the prior
		        -- code conflated them and used SUCCESS/IGNORED names that Go
		        -- never writes (Go uses COMPLETED; there is no IGNORED).
		        j.status = 'COMPLETED',
		        j.status IN ('COMPLETED', 'FAILED', 'CANCELLED', 'EXPIRED'),
		        split_part(j.code, ':', 1),
		        NULLIF(split_part(j.code, ':', 2), ''),
		        NULLIF(split_part(j.code, ':', 3), ''),
		        j.descriptor, j.metadata, j.connection_id,
		        j.created_at, j.updated_at, NOW()
		   FROM msg_dispatch_jobs j
		  WHERE j.id = ANY($1)
		    AND j.created_at >= $2 AND j.created_at <= $3
		 ON CONFLICT (id, created_at) DO UPDATE SET
		     status = EXCLUDED.status,
		     attempt_count = EXCLUDED.attempt_count,
		     last_attempt_at = EXCLUDED.last_attempt_at,
		     completed_at = EXCLUDED.completed_at,
		     duration_millis = EXCLUDED.duration_millis,
		     last_error = EXCLUDED.last_error,
		     is_completed = EXCLUDED.is_completed,
		     is_terminal = EXCLUDED.is_terminal,
		     connection_id = EXCLUDED.connection_id,
		     updated_at = EXCLUDED.updated_at,
		     projected_at = NOW()`, ids, minCreated, maxCreated); err != nil {
		return 0, fmt.Errorf("insert read: %w", err)
	}

	// Record the batch's value combinations in msg_dispatch_job_values_seen,
	// the lookup the filter options read (migration 182).
	if _, err := tx.Exec(ctx, jobValuesSeenSQL, ids, minCreated, maxCreated); err != nil {
		return 0, fmt.Errorf("record job values seen: %w", err)
	}

	// Index the declared searchable keys (migration 180) of the jobs that
	// qualify, in one statement; none runs when no qualifying job's
	// application declares a key.
	if keyAppNames, keyNames := declaredFor(p.keys.Declared(), keyApps); len(keyNames) > 0 {
		if _, err := tx.Exec(ctx, jobKeysSQL, keyIDs, keyAppNames, keyNames, minCreated, maxCreated); err != nil {
			return 0, fmt.Errorf("index job keys: %w", err)
		}
	}

	// The rows are locked since the claim, so updated_at is the value the read
	// row was just written from.
	if _, err := tx.Exec(ctx,
		`UPDATE msg_dispatch_jobs SET projected_at = updated_at
		  WHERE id = ANY($1)
		    AND created_at >= $2 AND created_at <= $3`,
		ids, minCreated, maxCreated); err != nil {
		return 0, fmt.Errorf("update projected_at: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit: %w", err)
	}
	return len(ids), nil
}
