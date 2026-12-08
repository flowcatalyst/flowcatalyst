-- +goose Up
-- Browser sessions: the fc_session cookie is an opaque random handle and this
-- table is the server-side record behind it (it used to be a signed JWT with no
-- record, so sign-out could only clear the browser's copy).
--
-- handle_hash is base64url (no padding) of SHA-256 over the handle's ASCII
-- bytes; the handle itself is never stored. Rows are bounded by the session TTL
-- and swept by the auth purger (DeleteExpired), so the table is not partitioned.
-- host_cookie is true when the issuing process sets Secure cookies (the
-- __Host- name rules); it replaces the JWT's host_cookie claim.
-- Per docs/foreign-keys.md, transactional session rows carry no foreign key;
-- principal.Repository.Delete removes them in the same transaction.
CREATE TABLE IF NOT EXISTS iam_sessions (
    handle_hash  TEXT PRIMARY KEY,
    principal_id VARCHAR(17) NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL,
    expires_at   TIMESTAMPTZ NOT NULL,
    host_cookie  BOOLEAN NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_iam_sessions_principal ON iam_sessions (principal_id);
CREATE INDEX IF NOT EXISTS idx_iam_sessions_expires ON iam_sessions (expires_at);

-- +goose Down
DROP TABLE IF EXISTS iam_sessions;
