-- Queries for oauth_resources (docs/mcp-auth-spec.md section 2).

-- name: OAuthResourceFindByURI :one
SELECT id, uri, application_id, application_code, name, created_at, updated_at
FROM oauth_resources
WHERE uri = $1;

-- name: OAuthResourceFindByApplication :many
SELECT id, uri, application_id, application_code, name, created_at, updated_at
FROM oauth_resources
WHERE application_id = $1
ORDER BY uri;

-- name: OAuthResourceFindByURIs :many
-- The resources with one of the given URIs, whichever application holds them.
SELECT id, uri, application_id, application_code, name, created_at, updated_at
FROM oauth_resources
WHERE uri = ANY(sqlc.arg(uris)::text[]);

-- name: OAuthResourceList :many
-- Every resource, or those of one application code.
SELECT id, uri, application_id, application_code, name, created_at, updated_at
FROM oauth_resources
WHERE (sqlc.narg(application_code)::text IS NULL OR application_code = sqlc.narg(application_code))
ORDER BY application_code, uri;

-- name: OAuthResourceUpsert :exec
INSERT INTO oauth_resources (id, uri, application_id, application_code, name, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (id) DO UPDATE SET
    name = EXCLUDED.name,
    updated_at = EXCLUDED.updated_at;

-- name: OAuthResourceDelete :exec
DELETE FROM oauth_resources WHERE id = $1;
