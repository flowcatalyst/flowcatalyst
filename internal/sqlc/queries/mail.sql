-- Queries for the mail record, the controls and the sender identities (docs/mail-spec.md sections
-- 4, 5, 7 and 8).

-- ── Ingest (section 4) ─────────────────────────────────────────────────

-- name: MailIngestKeyInsert :execrows
-- An item's id or idempotency key; 0 rows when it is already there (a duplicate).
INSERT INTO mail_ingest_keys (application_id, kind, client_key, key, message_id, created_at)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (application_id, kind, client_key, key) DO NOTHING;

-- name: MailIngestKeyFind :one
SELECT message_id FROM mail_ingest_keys
WHERE application_id = $1 AND kind = $2 AND client_key = $3 AND key = $4;

-- name: MailIngestKeysPrune :execrows
-- The maintenance pass: ingest keys older than the cutoff, a batch at a time.
DELETE FROM mail_ingest_keys
WHERE ctid = ANY (ARRAY(SELECT k.ctid FROM mail_ingest_keys k
                        WHERE k.created_at < sqlc.arg(before)::timestamptz LIMIT sqlc.arg(batch)::int));

-- name: MailMessageInsert :exec
INSERT INTO mail_messages (id, created_at, application_id, application_code, client_id, type_id, type_code,
                           sender_code, reply_to, subject, text_body, html_body, headers, reference,
                           correlation_id, idempotency_key, expires_at, received_by)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18);

-- name: MailDeliveriesInsert :exec
-- The deliveries of accepted messages, one per recipient, PENDING and due at once.
INSERT INTO mail_deliveries (id, created_at, message_id, application_id, client_id, type_id, subdomain,
                             recipient, recipient_lower, role, fingerprint, status, next_attempt_at,
                             expires_at, updated_at)
SELECT unnest(sqlc.arg(ids)::text[]), sqlc.arg(created_at), unnest(sqlc.arg(message_ids)::text[]),
       unnest(sqlc.arg(application_ids)::text[]), NULLIF(unnest(sqlc.arg(client_ids)::text[]), ''),
       unnest(sqlc.arg(type_ids)::text[]), unnest(sqlc.arg(subdomains)::text[]),
       unnest(sqlc.arg(recipients)::text[]), unnest(sqlc.arg(recipients_lower)::text[]),
       unnest(sqlc.arg(roles)::text[]), unnest(sqlc.arg(fingerprints)::bytea[]), 'PENDING',
       sqlc.arg(created_at), unnest(sqlc.arg(expires_ats)::timestamptz[]), sqlc.arg(created_at);

-- name: MailIngestedNotify :exec
SELECT pg_notify('fc_mail_ingested', '');

-- name: MailSenderCodeExists :one
-- Whether a sender of the code exists for the application and the client or the platform.
SELECT EXISTS (SELECT 1 FROM mail_senders
               WHERE application_id = sqlc.arg(application_id) AND code = sqlc.arg(code)
                 AND (client_id IS NULL OR client_id = sqlc.narg(client_id)))::boolean;

-- ── Settings (section 5.8) ─────────────────────────────────────────────

-- name: MailAppSettingsFind :one
SELECT application_id, ingest_paused, ingest_rate, ingest_burst, recipient_per_hour, recipient_per_day,
       updated_at, updated_by
FROM mail_app_settings WHERE application_id = $1;

-- name: MailAppSettingsList :many
SELECT application_id, ingest_paused, ingest_rate, ingest_burst, recipient_per_hour, recipient_per_day,
       updated_at, updated_by
FROM mail_app_settings;

-- name: MailAppSettingsUpsert :exec
INSERT INTO mail_app_settings (application_id, ingest_paused, ingest_rate, ingest_burst, recipient_per_hour,
                               recipient_per_day, updated_at, updated_by)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (application_id) DO UPDATE SET
    ingest_paused = EXCLUDED.ingest_paused, ingest_rate = EXCLUDED.ingest_rate,
    ingest_burst = EXCLUDED.ingest_burst, recipient_per_hour = EXCLUDED.recipient_per_hour,
    recipient_per_day = EXCLUDED.recipient_per_day, updated_at = EXCLUDED.updated_at,
    updated_by = EXCLUDED.updated_by;

-- ── The sender loop (section 5.1) ──────────────────────────────────────

-- name: MailDeliveriesDue :many
SELECT id, created_at FROM mail_deliveries
WHERE status IN ('PENDING', 'HELD') AND next_attempt_at <= sqlc.arg(now)::timestamptz
ORDER BY next_attempt_at
LIMIT sqlc.arg(batch)::int;

-- name: MailDeliveriesDueCount :one
SELECT count(*)::bigint FROM mail_deliveries
WHERE status IN ('PENDING', 'HELD') AND next_attempt_at <= sqlc.arg(now)::timestamptz;

-- name: MailClientLock :exec
-- The decision lock of one client (or of an application's mail with no client), held to commit.
SELECT pg_advisory_xact_lock(hashtextextended('fc_mail:' || sqlc.arg(key)::text, 0));

-- name: MailDeliveryForUpdate :one
SELECT d.id, d.created_at, d.message_id, d.application_id, d.client_id, d.type_id, d.subdomain, d.recipient,
       d.recipient_lower, d.role, d.fingerprint, d.status, d.reason, d.next_attempt_at, d.attempts,
       d.lease_until, d.expires_at, d.counted_at, d.provider, d.provider_message_id, d.sent_at,
       d.delivered_at, d.bounced_at, d.bounce_permanent, d.complained_at, d.dropped_at, d.last_error,
       d.updated_at
FROM mail_deliveries d
WHERE d.id = $1 AND d.created_at = $2
FOR UPDATE;

-- name: MailDeliveryFind :one
-- A delivery by its id alone (a callback): the newest row of that id.
SELECT d.id, d.created_at, d.message_id, d.application_id, d.client_id, d.type_id, d.subdomain, d.recipient,
       d.recipient_lower, d.role, d.fingerprint, d.status, d.reason, d.next_attempt_at, d.attempts,
       d.lease_until, d.expires_at, d.counted_at, d.provider, d.provider_message_id, d.sent_at,
       d.delivered_at, d.bounced_at, d.bounce_permanent, d.complained_at, d.dropped_at, d.last_error,
       d.updated_at
FROM mail_deliveries d
WHERE d.id = $1
ORDER BY d.created_at DESC
LIMIT 1;

-- name: MailDeliveryFindByProviderMessage :one
SELECT d.id, d.created_at
FROM mail_deliveries d
WHERE d.provider_message_id = sqlc.arg(provider_message_id) AND d.recipient_lower = sqlc.arg(recipient_lower)
ORDER BY d.created_at DESC
LIMIT 1;

-- name: MailMessageGet :one
SELECT id, created_at, application_id, application_code, client_id, type_id, type_code, sender_code, reply_to,
       subject, text_body, html_body, headers, reference, correlation_id, idempotency_key, expires_at,
       bodies_removed_at, received_by
FROM mail_messages
WHERE id = $1 AND created_at = $2;

-- name: MailPaused :one
-- The pause that covers a delivery, if any: the application, the application and client, the type,
-- the type and client.
SELECT id, reason FROM mail_pauses
WHERE application_id = sqlc.arg(application_id)
  AND (client_id IS NULL OR client_id = sqlc.narg(client_id))
  AND (type_id IS NULL OR type_id = sqlc.arg(type_id)::text)
LIMIT 1;

-- name: MailRepeatSeen :one
SELECT EXISTS (SELECT 1 FROM mail_deliveries
               WHERE fingerprint = sqlc.arg(fingerprint) AND counted_at >= sqlc.arg(since)::timestamptz)::boolean;

-- name: MailSuppressed :one
SELECT EXISTS (SELECT 1 FROM mail_suppressions
               WHERE client_key = sqlc.arg(client_key) AND address_lower = sqlc.arg(address_lower))::boolean;

-- name: MailRecipientCounted :one
-- Deliveries to the address counted since the instant, for the application and client.
SELECT count(*)::bigint FROM mail_deliveries
WHERE application_id = sqlc.arg(application_id) AND client_id IS NOT DISTINCT FROM sqlc.narg(client_id)
  AND recipient_lower = sqlc.arg(recipient_lower) AND counted_at >= sqlc.arg(since)::timestamptz;

-- name: MailTypeCounted :one
-- A type's deliveries for a client counted in [from, until).
SELECT count(*)::bigint FROM mail_deliveries
WHERE type_id = sqlc.arg(type_id) AND client_id IS NOT DISTINCT FROM sqlc.narg(client_id)
  AND counted_at >= sqlc.arg(from_at)::timestamptz AND counted_at < sqlc.arg(until_at)::timestamptz;

-- name: MailLimitsFor :many
-- The limits that may cover a delivery of a client: per level, the client's own row and the
-- every-client row (the caller keeps the client's own).
SELECT l.id, l.level, l.client_id, l.application_id, l.subdomain, l.type_id, l.per_hour, l.per_day,
       l.per_month, l.action
FROM mail_limits l
WHERE (l.client_id IS NULL OR l.client_id = sqlc.arg(client_id)::text)
  AND ((l.level = 'CLIENT')
    OR (l.level = 'APPLICATION' AND l.application_id = sqlc.arg(application_id)::text)
    OR (l.level = 'SUBDOMAIN' AND l.application_id = sqlc.arg(application_id)::text AND l.subdomain = sqlc.arg(subdomain)::text)
    OR (l.level = 'TYPE' AND l.type_id = sqlc.arg(type_id)::text));

-- name: MailCounted :one
-- The sum of metering's counters of the mail types a limit level covers, for a client and a window.
-- level CLIENT: every mail type; APPLICATION: the application's; SUBDOMAIN: of that subdomain;
-- TYPE: the one type.
SELECT COALESCE(sum(c.quantity), 0)::bigint
FROM usage_counters c
JOIN mail_types t ON t.meter_id = c.meter_id
WHERE c.client_id = sqlc.arg(client_id) AND c.window_kind = sqlc.arg(window_kind) AND c.window_start = sqlc.arg(window_start)
  AND (sqlc.arg(level)::text = 'CLIENT'
    OR (sqlc.arg(level)::text = 'APPLICATION' AND t.application_id = sqlc.arg(application_id))
    OR (sqlc.arg(level)::text = 'SUBDOMAIN' AND t.application_id = sqlc.arg(application_id) AND t.subdomain = sqlc.arg(subdomain))
    OR (sqlc.arg(level)::text = 'TYPE' AND t.id = sqlc.arg(type_id)));

-- name: MailDeliveryHold :exec
UPDATE mail_deliveries SET status = 'HELD', next_attempt_at = sqlc.arg(next_attempt_at)::timestamptz,
    last_error = sqlc.narg(last_error), updated_at = sqlc.arg(now)::timestamptz
WHERE id = sqlc.arg(id) AND created_at = sqlc.arg(created_at);

-- name: MailDeliveryRetry :exec
-- Back to PENDING after a failed send (or a sender that does not resolve), due after the backoff.
UPDATE mail_deliveries SET status = 'PENDING', next_attempt_at = sqlc.arg(next_attempt_at)::timestamptz, lease_until = NULL,
    last_error = sqlc.narg(last_error), updated_at = sqlc.arg(now)::timestamptz
WHERE id = sqlc.arg(id) AND created_at = sqlc.arg(created_at);

-- name: MailDeliveryDrop :exec
UPDATE mail_deliveries SET status = 'DROPPED', reason = sqlc.arg(reason)::text, dropped_at = sqlc.arg(now)::timestamptz,
    next_attempt_at = NULL, lease_until = NULL, updated_at = sqlc.arg(now)::timestamptz
WHERE id = sqlc.arg(id) AND created_at = sqlc.arg(created_at);

-- name: MailDeliverySending :exec
-- Passed the controls: counted (once) and leased to a send.
UPDATE mail_deliveries SET status = 'SENDING', counted_at = COALESCE(counted_at, sqlc.arg(now)::timestamptz),
    attempts = attempts + 1, lease_until = sqlc.arg(lease_until)::timestamptz, next_attempt_at = NULL, updated_at = sqlc.arg(now)::timestamptz
WHERE id = sqlc.arg(id) AND created_at = sqlc.arg(created_at);

-- name: MailDeliverySent :exec
UPDATE mail_deliveries SET status = 'SENT', provider = sqlc.arg(provider)::text,
    provider_message_id = sqlc.narg(provider_message_id), sent_at = sqlc.arg(now)::timestamptz, lease_until = NULL,
    last_error = NULL, updated_at = sqlc.arg(now)::timestamptz
WHERE id = sqlc.arg(id) AND created_at = sqlc.arg(created_at);

-- name: MailDeliveryDelivered :exec
UPDATE mail_deliveries SET status = 'DELIVERED', delivered_at = sqlc.arg(at)::timestamptz, updated_at = sqlc.arg(now)::timestamptz
WHERE id = sqlc.arg(id) AND created_at = sqlc.arg(created_at);

-- name: MailDeliveryBounced :exec
UPDATE mail_deliveries SET status = 'BOUNCED', bounced_at = sqlc.arg(at)::timestamptz, bounce_permanent = sqlc.arg(permanent)::boolean,
    provider = COALESCE(provider, sqlc.narg(provider)), lease_until = NULL, next_attempt_at = NULL,
    updated_at = sqlc.arg(now)::timestamptz
WHERE id = sqlc.arg(id) AND created_at = sqlc.arg(created_at);

-- name: MailDeliveryComplained :exec
UPDATE mail_deliveries SET status = 'COMPLAINED', complained_at = sqlc.arg(at)::timestamptz, updated_at = sqlc.arg(now)::timestamptz
WHERE id = sqlc.arg(id) AND created_at = sqlc.arg(created_at);

-- name: MailLeasesRelease :execrows
-- Deliveries whose send lease ran out (the process died before the outcome): due again.
UPDATE mail_deliveries SET status = 'PENDING', next_attempt_at = sqlc.arg(now)::timestamptz, lease_until = NULL,
    updated_at = sqlc.arg(now)::timestamptz
WHERE status = 'SENDING' AND lease_until < sqlc.arg(now)::timestamptz;

-- name: MailDeliveriesRelease :execrows
-- A pause removed: the held deliveries it covered are due at once.
UPDATE mail_deliveries SET next_attempt_at = sqlc.arg(now)::timestamptz, updated_at = sqlc.arg(now)::timestamptz
WHERE status = 'HELD' AND application_id = sqlc.arg(application_id)
  AND (sqlc.narg(client_id)::text IS NULL OR client_id = sqlc.narg(client_id))
  AND (sqlc.narg(type_id)::text IS NULL OR type_id = sqlc.narg(type_id));

-- name: MailBodiesRemove :execrows
-- The maintenance pass: the bodies of messages older than the cutoff whose deliveries are all final.
UPDATE mail_messages m SET text_body = NULL, html_body = NULL, headers = NULL, bodies_removed_at = sqlc.arg(now)::timestamptz
WHERE (m.id, m.created_at) IN (
    SELECT mm.id, mm.created_at FROM mail_messages mm
    WHERE mm.bodies_removed_at IS NULL AND mm.created_at < sqlc.arg(before)::timestamptz
      AND NOT EXISTS (SELECT 1 FROM mail_deliveries d
                      WHERE d.message_id = mm.id AND d.status IN ('PENDING', 'HELD', 'SENDING'))
    LIMIT sqlc.arg(batch)::int);

-- ── The suppression list (section 5.4) ─────────────────────────────────

-- name: MailSuppressionAdd :exec
INSERT INTO mail_suppressions (id, client_key, address_lower, reason, provider, delivery_id, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (client_key, address_lower) DO NOTHING;

-- name: MailSuppressionFind :one
SELECT id, client_key, address_lower, reason, provider, delivery_id, created_at
FROM mail_suppressions WHERE id = $1;

-- name: MailSuppressionList :many
SELECT id, client_key, address_lower, reason, provider, delivery_id, created_at
FROM mail_suppressions
WHERE (sqlc.narg(client_key)::text IS NULL OR client_key = sqlc.narg(client_key))
  AND (sqlc.narg(address_lower)::text IS NULL OR address_lower = sqlc.narg(address_lower))
ORDER BY created_at DESC
LIMIT sqlc.arg(max_rows)::int;

-- name: MailSuppressionDelete :exec
DELETE FROM mail_suppressions WHERE id = $1;

-- ── Pauses (section 5.5) ───────────────────────────────────────────────

-- name: MailPauseInsert :execrows
INSERT INTO mail_pauses (id, application_id, client_id, type_id, reason, created_at, created_by)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT DO NOTHING;

-- name: MailPauseFind :one
SELECT id, application_id, client_id, type_id, reason, created_at, created_by FROM mail_pauses WHERE id = $1;

-- name: MailPauseFindByScope :one
SELECT id, application_id, client_id, type_id, reason, created_at, created_by FROM mail_pauses
WHERE application_id = sqlc.arg(application_id)
  AND client_id IS NOT DISTINCT FROM sqlc.narg(client_id)
  AND type_id IS NOT DISTINCT FROM sqlc.narg(type_id);

-- name: MailPauseList :many
SELECT id, application_id, client_id, type_id, reason, created_at, created_by FROM mail_pauses
WHERE (sqlc.narg(application_id)::text IS NULL OR application_id = sqlc.narg(application_id))
ORDER BY created_at DESC;

-- name: MailPauseDelete :exec
DELETE FROM mail_pauses WHERE id = $1;

-- ── Limits (section 5.2) ───────────────────────────────────────────────

-- name: MailLimitUpsert :exec
INSERT INTO mail_limits (id, level, client_id, application_id, subdomain, type_id, per_hour, per_day, per_month,
                         action, created_at, updated_at, updated_by)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
ON CONFLICT (id) DO UPDATE SET per_hour = EXCLUDED.per_hour, per_day = EXCLUDED.per_day,
    per_month = EXCLUDED.per_month, action = EXCLUDED.action, updated_at = EXCLUDED.updated_at,
    updated_by = EXCLUDED.updated_by;

-- name: MailLimitFind :one
SELECT id, level, client_id, application_id, subdomain, type_id, per_hour, per_day, per_month, action,
       created_at, updated_at, updated_by
FROM mail_limits WHERE id = $1;

-- name: MailLimitFindByScope :one
SELECT id, level, client_id, application_id, subdomain, type_id, per_hour, per_day, per_month, action,
       created_at, updated_at, updated_by
FROM mail_limits
WHERE level = sqlc.arg(level) AND client_id IS NOT DISTINCT FROM sqlc.narg(client_id)
  AND application_id IS NOT DISTINCT FROM sqlc.narg(application_id)
  AND subdomain IS NOT DISTINCT FROM sqlc.narg(subdomain) AND type_id IS NOT DISTINCT FROM sqlc.narg(type_id);

-- name: MailLimitList :many
SELECT id, level, client_id, application_id, subdomain, type_id, per_hour, per_day, per_month, action,
       created_at, updated_at, updated_by
FROM mail_limits
WHERE (sqlc.narg(application_id)::text IS NULL OR application_id = sqlc.narg(application_id))
  AND (sqlc.narg(client_id)::text IS NULL OR client_id = sqlc.narg(client_id))
ORDER BY level, created_at;

-- name: MailLimitDelete :exec
DELETE FROM mail_limits WHERE id = $1;

-- ── Domains and senders (section 7) ────────────────────────────────────

-- name: MailDomainUpsert :exec
INSERT INTO mail_domains (id, domain, client_id, ownership_token, ownership_verified_at, status, dns_records,
                          provider_status, checked_at, verified_at, created_at, updated_at, created_by)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
ON CONFLICT (id) DO UPDATE SET ownership_verified_at = EXCLUDED.ownership_verified_at, status = EXCLUDED.status,
    dns_records = EXCLUDED.dns_records, provider_status = EXCLUDED.provider_status,
    checked_at = EXCLUDED.checked_at, verified_at = EXCLUDED.verified_at, updated_at = EXCLUDED.updated_at;

-- name: MailDomainFind :one
SELECT id, domain, client_id, ownership_token, ownership_verified_at, status, dns_records, provider_status,
       checked_at, verified_at, created_at, updated_at, created_by
FROM mail_domains WHERE id = $1;

-- name: MailDomainFindByName :one
SELECT id, domain, client_id, ownership_token, ownership_verified_at, status, dns_records, provider_status,
       checked_at, verified_at, created_at, updated_at, created_by
FROM mail_domains WHERE domain = $1;

-- name: MailDomainList :many
SELECT id, domain, client_id, ownership_token, ownership_verified_at, status, dns_records, provider_status,
       checked_at, verified_at, created_at, updated_at, created_by
FROM mail_domains
WHERE (sqlc.narg(client_id)::text IS NULL OR client_id = sqlc.narg(client_id))
ORDER BY domain;

-- name: MailDomainsUnverified :many
SELECT id FROM mail_domains WHERE status = 'PENDING' ORDER BY created_at LIMIT 100;

-- name: MailDomainDelete :exec
DELETE FROM mail_domains WHERE id = $1;

-- name: MailDomainSenders :one
SELECT count(*)::bigint FROM mail_senders WHERE domain_id = $1;

-- name: MailSenderUpsert :exec
INSERT INTO mail_senders (id, application_id, client_id, code, local_part, display_name, domain_id, created_at,
                          updated_at, updated_by)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT (id) DO UPDATE SET local_part = EXCLUDED.local_part, display_name = EXCLUDED.display_name,
    domain_id = EXCLUDED.domain_id, updated_at = EXCLUDED.updated_at, updated_by = EXCLUDED.updated_by;

-- name: MailSenderFind :one
SELECT id, application_id, client_id, code, local_part, display_name, domain_id, created_at, updated_at, updated_by
FROM mail_senders WHERE id = $1;

-- name: MailSenderFindByScope :one
SELECT id, application_id, client_id, code, local_part, display_name, domain_id, created_at, updated_at, updated_by
FROM mail_senders
WHERE application_id = sqlc.arg(application_id) AND client_id IS NOT DISTINCT FROM sqlc.narg(client_id)
  AND code = sqlc.arg(code);

-- name: MailSenderList :many
SELECT id, application_id, client_id, code, local_part, display_name, domain_id, created_at, updated_at, updated_by
FROM mail_senders
WHERE (sqlc.narg(application_id)::text IS NULL OR application_id = sqlc.narg(application_id))
  AND (sqlc.narg(client_id)::text IS NULL OR client_id = sqlc.narg(client_id))
ORDER BY application_id, code;

-- name: MailSenderDelete :exec
DELETE FROM mail_senders WHERE id = $1;

-- ── The console's search (section 11) ──────────────────────────────────

-- name: MailDeliverySearch :many
SELECT d.id, d.created_at, d.message_id, d.application_id, d.client_id, d.type_id, d.recipient, d.role,
       d.status, d.reason, d.attempts, d.provider, d.sent_at, d.delivered_at, d.bounced_at, d.complained_at,
       d.dropped_at, d.last_error, d.updated_at, m.type_code, m.reference, m.subject
FROM mail_deliveries d
JOIN mail_messages m ON m.id = d.message_id AND m.created_at = d.created_at
WHERE (sqlc.narg(application_id)::text IS NULL OR d.application_id = sqlc.narg(application_id))
  AND (sqlc.narg(client_id)::text IS NULL OR d.client_id = sqlc.narg(client_id))
  AND (sqlc.narg(type_id)::text IS NULL OR d.type_id = sqlc.narg(type_id))
  AND (sqlc.narg(recipient_lower)::text IS NULL OR d.recipient_lower = sqlc.narg(recipient_lower))
  AND (sqlc.narg(status)::text IS NULL OR d.status = sqlc.narg(status))
  AND (sqlc.narg(reference)::text IS NULL OR m.reference = sqlc.narg(reference))
  AND (sqlc.narg(message_id)::text IS NULL OR d.message_id = sqlc.narg(message_id))
ORDER BY d.created_at DESC, d.id DESC
LIMIT sqlc.arg(max_rows)::int;
