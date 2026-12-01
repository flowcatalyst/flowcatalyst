-- Queries for msg_dispatch_job_descriptors.

-- name: DispatchJobDescriptorFindByID :one
SELECT id, code, application_code, name, description, created_at, updated_at
FROM msg_dispatch_job_descriptors
WHERE id = $1;

-- name: DispatchJobDescriptorFindByCode :one
SELECT id, code, application_code, name, description, created_at, updated_at
FROM msg_dispatch_job_descriptors
WHERE code = $1;

-- name: DispatchJobDescriptorFindAll :many
SELECT id, code, application_code, name, description, created_at, updated_at
FROM msg_dispatch_job_descriptors
ORDER BY code;

-- name: DispatchJobDescriptorFindByApplication :many
SELECT id, code, application_code, name, description, created_at, updated_at
FROM msg_dispatch_job_descriptors
WHERE application_code = $1
ORDER BY code;

-- name: DispatchJobDescriptorNamesByCodes :many
-- The catalogued names of the given job codes, for labelling a page of
-- dispatch jobs (one batched read; a code with no descriptor is absent).
SELECT code, name FROM msg_dispatch_job_descriptors WHERE code = ANY(@codes::text[]);

-- name: DispatchJobDescriptorUpsert :exec
INSERT INTO msg_dispatch_job_descriptors
    (id, code, application_code, name, description, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (id) DO UPDATE SET
    code = EXCLUDED.code,
    application_code = EXCLUDED.application_code,
    name = EXCLUDED.name,
    description = EXCLUDED.description,
    updated_at = EXCLUDED.updated_at;

-- name: DispatchJobDescriptorDelete :exec
DELETE FROM msg_dispatch_job_descriptors WHERE id = $1;
