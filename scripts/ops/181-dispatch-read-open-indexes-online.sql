-- Migration 181 PRODUCTION ONLINE INDEX BUILD (optional, run BEFORE deploying 181).
--
-- 181_dispatch_job_read_open_indexes.sql creates two partial indexes on the partitioned
-- projection msg_dispatch_jobs_read, over the jobs that are not COMPLETED:
--   idx_msg_dispatch_jobs_read_open_status_created         (status, created_at DESC)
--   idx_msg_dispatch_jobs_read_open_status_client_created  (status, client_id, created_at DESC)
-- CREATE INDEX on a partitioned parent builds every partition under one ACCESS EXCLUSIVE
-- lock (writes to the projection stall for the whole build), which is fine on a small
-- database and not on a busy one. This script builds them the online way
-- (docs/large-table-schema-changes.md): the parent index ON ONLY (invalid, no build), each
-- partition's index CONCURRENTLY, then ATTACH. Afterwards migration 181's CREATE ... IF NOT
-- EXISTS statements find the parent indexes and do nothing; only its DROP of the superseded
-- idx_msg_dispatch_jobs_read_status_created runs (brief lock, no build).
--
-- Each build scans its partition once but writes few entries (about one job in a hundred is
-- not COMPLETED), so it is far quicker than a full index of the same partition.
--
-- Run with psql (the \gexec statements must run outside a transaction):
--     psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -f scripts/ops/181-dispatch-read-open-indexes-online.sql
-- Re-runnable: a finished step is skipped. A failed CONCURRENTLY build leaves an INVALID
-- index on that partition; drop it (DROP INDEX CONCURRENTLY <name>) and re-run.

CREATE INDEX IF NOT EXISTS idx_msg_dispatch_jobs_read_open_status_created
    ON ONLY msg_dispatch_jobs_read (status, created_at DESC) WHERE status <> 'COMPLETED';
CREATE INDEX IF NOT EXISTS idx_msg_dispatch_jobs_read_open_status_client_created
    ON ONLY msg_dispatch_jobs_read (status, client_id, created_at DESC) WHERE status <> 'COMPLETED';

-- One concurrent build per partition per index.
SELECT format('CREATE INDEX CONCURRENTLY IF NOT EXISTS %I ON %I %s', c.relname || '_' || i.suffix, c.relname, i.cols)
  FROM pg_inherits h
  JOIN pg_class c ON c.oid = h.inhrelid
  CROSS JOIN (VALUES
        ('open_status_created_idx',        '(status, created_at DESC) WHERE status <> ''COMPLETED'''),
        ('open_status_client_created_idx', '(status, client_id, created_at DESC) WHERE status <> ''COMPLETED''')
  ) AS i(suffix, cols)
 WHERE h.inhparent = 'msg_dispatch_jobs_read'::regclass
 ORDER BY c.relname, i.suffix
\gexec

-- Attach each partition's index to its parent index (skipping the ones already attached).
SELECT format('ALTER INDEX %I ATTACH PARTITION %I', p.parent_index, c.relname || '_' || p.suffix)
  FROM pg_inherits h
  JOIN pg_class c ON c.oid = h.inhrelid
  CROSS JOIN (VALUES
        ('idx_msg_dispatch_jobs_read_open_status_created',        'open_status_created_idx'),
        ('idx_msg_dispatch_jobs_read_open_status_client_created', 'open_status_client_created_idx')
  ) AS p(parent_index, suffix)
 WHERE h.inhparent = 'msg_dispatch_jobs_read'::regclass
   AND NOT EXISTS (
        SELECT 1 FROM pg_inherits ih
         WHERE ih.inhrelid = (c.relname || '_' || p.suffix)::regclass
           AND ih.inhparent = p.parent_index::regclass)
 ORDER BY c.relname, p.suffix
\gexec

-- Check afterwards: every partition index valid and attached.
SELECT c.relname AS partition_index, i.indisvalid AS valid, p.relname AS parent_index
  FROM pg_index i
  JOIN pg_class c ON c.oid = i.indexrelid
  LEFT JOIN pg_inherits ih ON ih.inhrelid = c.oid
  LEFT JOIN pg_class p ON p.oid = ih.inhparent
 WHERE i.indrelid IN (SELECT inhrelid FROM pg_inherits WHERE inhparent = 'msg_dispatch_jobs_read'::regclass)
   AND c.relname LIKE '%\_open\_status\_%\_idx'
 ORDER BY 1;
