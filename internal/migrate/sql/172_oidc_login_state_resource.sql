-- +goose Up
-- The resource parameter (RFC 8707) of an /oauth/authorize request that an SSO sign-in
-- interrupts (docs/mcp-auth-spec.md section 3.4): kept with the other oauth_* parameters so the
-- resumed request still asks for a token for that resource. As given by the client; checked
-- when /oauth/authorize runs again. Nullable: absent for the platform itself.
ALTER TABLE oauth_oidc_login_states ADD COLUMN IF NOT EXISTS oauth_resource VARCHAR(1000);

-- +goose Down
ALTER TABLE oauth_oidc_login_states DROP COLUMN IF EXISTS oauth_resource;
