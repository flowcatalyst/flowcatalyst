-- +goose Up
-- A subscription PAUSED before 2026-12-10 made no jobs; that meaning is now
-- DISABLED, and PAUSED holds jobs instead (owner's ruling 2026-12-10). Every
-- existing PAUSED subscription becomes DISABLED so none changes behaviour on
-- upgrade. Connections keep PAUSED: its meaning (hold) is unchanged.
UPDATE msg_subscriptions
   SET status = 'DISABLED', updated_at = NOW()
 WHERE status = 'PAUSED';

-- No Down: a PAUSED row written after the upgrade could not be told apart.
