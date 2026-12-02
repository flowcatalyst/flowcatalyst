-- +goose Up
-- Store an application's OpenAPI document and an event type's schema as the
-- text that was sent (json) rather than parsed (jsonb). jsonb re-sorts object
-- keys (by length, then bytes), so the console's API docs and event schema
-- pages listed properties in that order instead of the order the author wrote
-- them in. json keeps the document byte for byte.
--
-- Rows written before this migration keep jsonb's order: it is all that was
-- stored. A spec or schema regains its written order the next time its
-- content changes (both syncs compare meaning, not text, so re-sending the
-- same document is still "unchanged" and is not rewritten).
--
-- Nothing queries inside either column (no operators, indexes or views on
-- them); the platform reads and writes them whole. json has no equality
-- operator, so a migration that matches a stored schema compares
-- schema_content::jsonb = '...'::jsonb. 070, 072, 074, 091, 101, 124 and 126
-- were changed to do so in the same commit as this one: a database whose
-- ledger was lost runs them again after this migration (migrate.go,
-- AllowMissing), and the cast works on either column type.
--
-- Cost: both tables are small (one row per schema version, one per synced
-- spec version); the type change rewrites each under an ACCESS EXCLUSIVE lock
-- for well under the lock timeout.
SET LOCAL lock_timeout = '5s';

ALTER TABLE msg_event_type_spec_versions
    ALTER COLUMN schema_content TYPE json USING schema_content::json;

ALTER TABLE app_application_openapi_specs
    ALTER COLUMN spec TYPE json USING spec::json;

-- +goose Down
SET LOCAL lock_timeout = '5s';

ALTER TABLE app_application_openapi_specs
    ALTER COLUMN spec TYPE jsonb USING spec::jsonb;

ALTER TABLE msg_event_type_spec_versions
    ALTER COLUMN schema_content TYPE jsonb USING schema_content::jsonb;
