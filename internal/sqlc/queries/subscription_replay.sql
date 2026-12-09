-- name: SubscriptionReplayInsert :exec
-- to_at is the transaction's time: the worker replays what was created before
-- it and leaves everything after to live fan-out.
INSERT INTO msg_subscription_replays (id, subscription_id, client_id, from_at, to_at, status, requested_by)
VALUES ($1, $2, $3, $4, NOW(), 'PENDING', $5);

-- name: SubscriptionReplayPruneFinished :exec
-- Keeps the subscription's newest 20 finished replays; a live one is never
-- touched.
DELETE FROM msg_subscription_replays d
 WHERE d.subscription_id = $1
   AND d.status NOT IN ('PENDING', 'RUNNING')
   AND d.id NOT IN (SELECT r.id FROM msg_subscription_replays r
                   WHERE r.subscription_id = $1
                     AND r.status NOT IN ('PENDING', 'RUNNING')
                   ORDER BY r.created_at DESC, r.id DESC
                   LIMIT 20);

-- name: SubscriptionReplayCancel :one
-- Cancels a live replay in one statement; no row means it was not live.
UPDATE msg_subscription_replays
   SET status = 'CANCELLED', finished_at = NOW(), updated_at = NOW()
 WHERE id = $1 AND status IN ('PENDING', 'RUNNING')
RETURNING id;

-- name: SubscriptionReplayFindByID :one
SELECT * FROM msg_subscription_replays WHERE id = $1;

-- name: SubscriptionReplayFindLive :one
SELECT * FROM msg_subscription_replays
 WHERE subscription_id = $1 AND status IN ('PENDING', 'RUNNING');

-- name: SubscriptionReplayListRecent :many
SELECT * FROM msg_subscription_replays
 WHERE subscription_id = $1
 ORDER BY created_at DESC, id DESC
 LIMIT $2;
