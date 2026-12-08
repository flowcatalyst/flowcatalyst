-- +goose Up
-- Per-OAuth-client access-token signing algorithm (access_token_signed_response_alg).
-- NULL = the platform default (FC_JWT_ACCESS_TOKEN_ALG, RS256 unless overridden).
-- ML-DSA-65 is the post-quantum option (FIPS 204 / RFC 9964). EdDSA is deliberately
-- not selectable per client.
--
-- Cost: oauth_clients is a small table (one row per OAuth client); a nullable
-- column add with no default is metadata-only.
SET LOCAL lock_timeout = '5s';

ALTER TABLE oauth_clients
    ADD COLUMN IF NOT EXISTS access_token_signed_response_alg TEXT;

ALTER TABLE oauth_clients
    DROP CONSTRAINT IF EXISTS oauth_clients_access_token_alg_check;
ALTER TABLE oauth_clients
    ADD CONSTRAINT oauth_clients_access_token_alg_check
    CHECK (access_token_signed_response_alg IS NULL
           OR access_token_signed_response_alg IN ('RS256', 'ML-DSA-65'));

-- +goose Down
ALTER TABLE oauth_clients DROP CONSTRAINT IF EXISTS oauth_clients_access_token_alg_check;
ALTER TABLE oauth_clients DROP COLUMN IF EXISTS access_token_signed_response_alg;
