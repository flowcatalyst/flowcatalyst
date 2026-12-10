-- +goose Up
-- Subscriptions and connections gain DISABLED (owner's ruling 2026-12-10):
-- PAUSED holds jobs (they are made and wait PENDING), DISABLED is off (no
-- jobs are made). subscription.Status and connection.Status in
-- internal/platform/{subscription,connection}/entity.go. Both tables are
-- small (configuration, not traffic), so the checks are replaced in place.
ALTER TABLE msg_subscriptions DROP CONSTRAINT IF EXISTS chk_msg_subscriptions_status;
ALTER TABLE msg_subscriptions
    ADD CONSTRAINT chk_msg_subscriptions_status
    CHECK (status IN ('ACTIVE', 'PAUSED', 'DISABLED'));

ALTER TABLE msg_connections DROP CONSTRAINT IF EXISTS chk_msg_connections_status;
ALTER TABLE msg_connections
    ADD CONSTRAINT chk_msg_connections_status
    CHECK (status IN ('ACTIVE', 'PAUSED', 'DISABLED'));

-- +goose Down
-- Refused while a row is DISABLED (the two-value check would not hold).
ALTER TABLE msg_subscriptions DROP CONSTRAINT IF EXISTS chk_msg_subscriptions_status;
ALTER TABLE msg_subscriptions
    ADD CONSTRAINT chk_msg_subscriptions_status
    CHECK (status IN ('ACTIVE', 'PAUSED'));

ALTER TABLE msg_connections DROP CONSTRAINT IF EXISTS chk_msg_connections_status;
ALTER TABLE msg_connections
    ADD CONSTRAINT chk_msg_connections_status
    CHECK (status IN ('ACTIVE', 'PAUSED'));
