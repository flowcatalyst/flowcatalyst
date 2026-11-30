-- +goose Up
-- Per-OAuth-client ID-token signing algorithm (OIDC client metadata
-- id_token_signed_response_alg). NULL = RS256, the default. EdDSA (Ed25519, RFC 8037) is the
-- small, fast option; ML-DSA-65 is the post-quantum option (FIPS 204 / RFC 9802).
--
-- Cost: oauth_clients is a small table (one row per OAuth client); a nullable
-- column add with no default is metadata-only.
SET LOCAL lock_timeout = '5s';

ALTER TABLE oauth_clients
    ADD COLUMN IF NOT EXISTS id_token_signed_response_alg TEXT;

ALTER TABLE oauth_clients
    DROP CONSTRAINT IF EXISTS oauth_clients_id_token_alg_check;
ALTER TABLE oauth_clients
    ADD CONSTRAINT oauth_clients_id_token_alg_check
    CHECK (id_token_signed_response_alg IS NULL
           OR id_token_signed_response_alg IN ('RS256', 'EdDSA', 'ML-DSA-65'));

-- +goose Down
ALTER TABLE oauth_clients DROP CONSTRAINT IF EXISTS oauth_clients_id_token_alg_check;
ALTER TABLE oauth_clients DROP COLUMN IF EXISTS id_token_signed_response_alg;
