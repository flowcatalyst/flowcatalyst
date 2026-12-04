-- Queries for mail_types (docs/mail-spec.md section 2).

-- name: MailTypeFindByCode :one
SELECT id, code, application_id, application_code, subdomain, aggregate, message_name, name, description,
       declared_repeat_window_seconds, repeat_window_seconds, essential, meter_id, created_at, updated_at
FROM mail_types
WHERE code = $1;

-- name: MailTypeFindByID :one
SELECT id, code, application_id, application_code, subdomain, aggregate, message_name, name, description,
       declared_repeat_window_seconds, repeat_window_seconds, essential, meter_id, created_at, updated_at
FROM mail_types
WHERE id = $1;

-- name: MailTypeFindByApplication :many
SELECT id, code, application_id, application_code, subdomain, aggregate, message_name, name, description,
       declared_repeat_window_seconds, repeat_window_seconds, essential, meter_id, created_at, updated_at
FROM mail_types
WHERE application_id = $1
ORDER BY code;

-- name: MailTypeList :many
-- Every type, or the types of one application code.
SELECT id, code, application_id, application_code, subdomain, aggregate, message_name, name, description,
       declared_repeat_window_seconds, repeat_window_seconds, essential, meter_id, created_at, updated_at
FROM mail_types
WHERE (sqlc.narg(application_code)::text IS NULL OR application_code = sqlc.narg(application_code))
ORDER BY code;

-- name: MailTypeUpsert :exec
-- The sync writes the declared fields; the operator's settings (repeat_window_seconds, essential)
-- are written only by MailTypeSetSettings, so a sync never undoes them.
INSERT INTO mail_types
    (id, code, application_id, application_code, subdomain, aggregate, message_name, name, description,
     declared_repeat_window_seconds, repeat_window_seconds, essential, meter_id, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, NULL, FALSE, $11, $12, $13)
ON CONFLICT (id) DO UPDATE SET
    name = EXCLUDED.name,
    description = EXCLUDED.description,
    declared_repeat_window_seconds = EXCLUDED.declared_repeat_window_seconds,
    updated_at = EXCLUDED.updated_at;

-- name: MailTypeSetSettings :exec
UPDATE mail_types
SET essential = $2, repeat_window_seconds = $3, updated_at = $4
WHERE id = $1;
