-- +goose Up
-- Synthetic (test / smoke-test) marker on USER principals.
-- Synthetic principals are non-human accounts used for automated smoke and QA
-- checks: they never receive platform email, cannot hold ANCHOR scope,
-- platform roles, or all-applications access, are surfaced with a badge in the
-- Users UI, and carry `"synthetic": true` on minted tokens.
ALTER TABLE iam_principals
    ADD COLUMN IF NOT EXISTS synthetic BOOLEAN NOT NULL DEFAULT FALSE;
