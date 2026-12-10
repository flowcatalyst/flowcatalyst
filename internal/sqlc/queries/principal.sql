-- Queries for iam_principals + junction tables.
--
-- The schema stores user-identity fields as flat columns (email, email_domain,
-- idp_type, external_idp_id, password_hash, last_login_at, dev_client_secret_ref,
-- dev_client_secret_updated_at) rather than the JSONB blobs the Go entity
-- carries. Mapping happens in repository.go. Column order in every
-- SELECT/INSERT list must match the table's physical column order
-- (dev_client_secret_ref/dev_client_secret_updated_at then sessions_valid_after
-- last — appended by migrations 039 and 116) so sqlc maps rows onto the shared
-- IamPrincipal model instead of generating a bespoke per-query Row type.

-- name: PrincipalFindByID :one
SELECT id, type, scope, client_id, application_id, name, active,
       email, email_domain, idp_type, external_idp_id, password_hash,
       last_login_at, service_account_id, created_at, updated_at, all_applications,
       dev_client_secret_ref, dev_client_secret_updated_at, sessions_valid_after,
       synthetic
FROM iam_principals
WHERE id = $1;

-- name: PrincipalFindByEmail :one
-- Case-insensitive match: emails are stored lower-cased (see repository.Persist),
-- but callers pass values from sources whose casing we don't control (OIDC
-- tokens, the login form). LOWER(email) also finds any legacy mixed-case row so
-- the login self-heal can normalise it. The repo lower-cases $1 before binding.
SELECT id, type, scope, client_id, application_id, name, active,
       email, email_domain, idp_type, external_idp_id, password_hash,
       last_login_at, service_account_id, created_at, updated_at, all_applications,
       dev_client_secret_ref, dev_client_secret_updated_at, sessions_valid_after,
       synthetic
FROM iam_principals
WHERE type = 'USER' AND LOWER(email) = $1;

-- name: PrincipalFindAll :many
SELECT id, type, scope, client_id, application_id, name, active,
       email, email_domain, idp_type, external_idp_id, password_hash,
       last_login_at, service_account_id, created_at, updated_at, all_applications,
       dev_client_secret_ref, dev_client_secret_updated_at, sessions_valid_after,
       synthetic
FROM iam_principals
ORDER BY created_at DESC;

-- name: PrincipalFindByServiceAccount :one
SELECT id, type, scope, client_id, application_id, name, active,
       email, email_domain, idp_type, external_idp_id, password_hash,
       last_login_at, service_account_id, created_at, updated_at, all_applications,
       dev_client_secret_ref, dev_client_secret_updated_at, sessions_valid_after,
       synthetic
FROM iam_principals
WHERE type = 'SERVICE' AND service_account_id = $1;

-- name: PrincipalFindUsersByEmailDomain :many
-- Backs the email-domain-mapping provider-move flow: every USER on the domain
-- is affected when the domain's auth method changes. email_domain is stored
-- lower-cased (derived in repository.Persist); the repo lower-cases $1.
SELECT id, type, scope, client_id, application_id, name, active,
       email, email_domain, idp_type, external_idp_id, password_hash,
       last_login_at, service_account_id, created_at, updated_at, all_applications,
       dev_client_secret_ref, dev_client_secret_updated_at, sessions_valid_after,
       synthetic
FROM iam_principals
WHERE type = 'USER' AND email_domain = $1
ORDER BY email;

-- name: PrincipalFindByRole :many
-- Backs the Developer Users admin page (generalises the previous
-- hardcoded-to-platform:client-admin FindClientAdminEmails query).
SELECT p.id, p.type, p.scope, p.client_id, p.application_id, p.name, p.active,
       p.email, p.email_domain, p.idp_type, p.external_idp_id, p.password_hash,
       p.last_login_at, p.service_account_id, p.created_at, p.updated_at, p.all_applications,
       p.dev_client_secret_ref, p.dev_client_secret_updated_at, p.sessions_valid_after,
       p.synthetic
FROM iam_principals p
JOIN iam_principal_roles pr ON pr.principal_id = p.id
WHERE pr.role_name = $1
ORDER BY p.name;

-- name: PrincipalUpsert :exec
INSERT INTO iam_principals
    (id, type, scope, client_id, application_id, name, active,
     email, email_domain, idp_type, external_idp_id, password_hash,
     last_login_at, service_account_id, all_applications, created_at, updated_at,
     dev_client_secret_ref, dev_client_secret_updated_at, synthetic)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20)
ON CONFLICT (id) DO UPDATE SET
    type = EXCLUDED.type,
    scope = EXCLUDED.scope,
    client_id = EXCLUDED.client_id,
    application_id = EXCLUDED.application_id,
    name = EXCLUDED.name,
    active = EXCLUDED.active,
    email = EXCLUDED.email,
    email_domain = EXCLUDED.email_domain,
    idp_type = EXCLUDED.idp_type,
    external_idp_id = EXCLUDED.external_idp_id,
    password_hash = EXCLUDED.password_hash,
    last_login_at = EXCLUDED.last_login_at,
    service_account_id = EXCLUDED.service_account_id,
    all_applications = EXCLUDED.all_applications,
    updated_at = EXCLUDED.updated_at,
    dev_client_secret_ref = EXCLUDED.dev_client_secret_ref,
    dev_client_secret_updated_at = EXCLUDED.dev_client_secret_updated_at,
    synthetic = EXCLUDED.synthetic;

-- name: PrincipalBumpSessionsValidAfter :exec
-- Ends every browser session minted before $2 (see migration 116). Deliberately
-- NOT part of PrincipalUpsert: an entity loaded earlier must never write back a
-- stale value over a concurrent bump. GREATEST keeps the stamp monotonic.
UPDATE iam_principals
SET sessions_valid_after = GREATEST(COALESCE(sessions_valid_after, $2), $2)
WHERE id = $1;

-- name: PrincipalDelete :exec
DELETE FROM iam_principals WHERE id = $1;

-- iam_principal_application_access + iam_client_access_grants do NOT have
-- FK ON DELETE CASCADE on principal_id (only iam_principal_roles does), so
-- Delete has to clean them explicitly. Mirrors the wire contract's delete() + Persist::delete.

-- name: PrincipalApplicationAccessClear :exec
DELETE FROM iam_principal_application_access WHERE principal_id = $1;

-- name: PrincipalClientAccessGrantsClear :exec
DELETE FROM iam_client_access_grants WHERE principal_id = $1;

-- A user's pending email PINs, remembered devices and reset-approval
-- requests are transactional rows with no foreign key (migration 114,
-- docs/foreign-keys.md), so Delete removes them itself.

-- name: PrincipalMfaEmailPinsClear :exec
DELETE FROM iam_mfa_email_pins WHERE principal_id = $1;

-- name: PrincipalMfaTrustedDevicesClear :exec
DELETE FROM iam_mfa_trusted_devices WHERE principal_id = $1;

-- name: PrincipalResetApprovalRequestsClear :exec
DELETE FROM iam_reset_approval_requests WHERE principal_id = $1;
