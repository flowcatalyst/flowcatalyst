-- +goose Up
-- Opaque platform-audience bearer access tokens (Phase 2a: fcdev-cli).
--
-- token_hash is base64url (no padding) of SHA-256 over the full raw token
-- ("fc_at_<43-char-base64url>"); the raw token is never stored. Rows are
-- bounded by the access-token TTL and swept by the auth purger
-- (AccessTokenDeleteExpired), so the table is not partitioned.
--
-- scope_mask is NULL when the login requested no explicit permission scopes
-- (full live principal permissions apply); non-NULL narrows live permissions
-- to the intersection with scope_mask.
--
-- Per docs/foreign-keys.md, transactional token rows carry no foreign key;
-- principal.Repository.Delete removes them in the same transaction.
CREATE TABLE IF NOT EXISTS iam_access_tokens (
    token_hash      TEXT PRIMARY KEY,
    principal_id    VARCHAR(17) NOT NULL,
    oauth_client_id TEXT,
    token_family    TEXT,
    scope_mask      TEXT[],
    created_at      TIMESTAMPTZ NOT NULL,
    expires_at      TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_iam_access_tokens_principal ON iam_access_tokens (principal_id);
CREATE INDEX IF NOT EXISTS idx_iam_access_tokens_expires ON iam_access_tokens (expires_at);
CREATE INDEX IF NOT EXISTS idx_iam_access_tokens_family ON iam_access_tokens (token_family) WHERE token_family IS NOT NULL;

-- +goose Down
DROP TABLE IF EXISTS iam_access_tokens;
