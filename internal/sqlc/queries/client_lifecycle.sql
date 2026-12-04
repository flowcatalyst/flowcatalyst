-- Client lifecycle (docs/client-lifecycle-spec.md): the answer an application reads about the
-- clients it has an entitlement row for, and the revision every change to it raises.

-- name: ClientStatesForApplication :many
-- Every client that has an entitlement row for the application and still exists, by client id.
-- A pair with no revision row answers 0.
SELECT c.id AS client_id,
       c.identifier,
       c.status,
       cc.enabled,
       cc.created_at AS entitled_at,
       COALESCE(r.revision, 0)::bigint AS revision,
       o.id AS offboarding_id,
       o.announced_at AS offboarding_announced_at,
       o.offboard_date AS offboarding_date,
       o.claimed_at AS offboarding_claimed_at
  FROM app_client_configs cc
  JOIN tnt_clients c ON c.id = cc.client_id
  LEFT JOIN app_client_lifecycle_revisions r
         ON r.application_id = cc.application_id AND r.client_id = cc.client_id
  -- The open or claimed offboarding of the pair (at most one: the partial unique index).
  LEFT JOIN tnt_client_offboardings o
         ON o.application_id = cc.application_id AND o.client_id = cc.client_id
        AND o.status IN ('OPEN', 'CLAIMED')
 WHERE cc.application_id = @application_id
 ORDER BY c.id;

-- name: ClientStateForApplication :many
-- One client's answer to the application; no row when it has no entitlement row or no longer
-- exists.
SELECT c.id AS client_id,
       c.identifier,
       c.status,
       cc.enabled,
       cc.created_at AS entitled_at,
       COALESCE(r.revision, 0)::bigint AS revision,
       o.id AS offboarding_id,
       o.announced_at AS offboarding_announced_at,
       o.offboard_date AS offboarding_date,
       o.claimed_at AS offboarding_claimed_at
  FROM app_client_configs cc
  JOIN tnt_clients c ON c.id = cc.client_id
  LEFT JOIN app_client_lifecycle_revisions r
         ON r.application_id = cc.application_id AND r.client_id = cc.client_id
  -- The open or claimed offboarding of the pair (at most one: the partial unique index).
  LEFT JOIN tnt_client_offboardings o
         ON o.application_id = cc.application_id AND o.client_id = cc.client_id
        AND o.status IN ('OPEN', 'CLAIMED')
 WHERE cc.application_id = @application_id
   AND cc.client_id = @client_id;

-- name: ClientLifecycleRaiseRevisions :many
-- Raises the revision of each (application, client) pair concerned by a change, in the change's
-- transaction, and returns each application with its code. The applications are the ones named,
-- and, with all_applications, every application with an entitlement row for the client (enabled
-- or not); only applications that exist. ON CONFLICT DO UPDATE locks a pair's row before it takes
-- the new value, so two changes to one pair get increasing values in commit order; the rows are
-- taken in application id order, so two changes never lock them in opposite orders.
WITH raised AS (
    INSERT INTO app_client_lifecycle_revisions (application_id, client_id, revision, changed_at)
    SELECT a.id, @client_id::varchar, nextval('app_client_lifecycle_revision_seq'), @changed_at::timestamptz
      FROM app_applications a
     WHERE a.id = ANY(@application_ids::varchar[])
        OR (@all_applications::boolean AND a.id IN (
                SELECT cc.application_id FROM app_client_configs cc WHERE cc.client_id = @client_id::varchar))
     ORDER BY a.id
    ON CONFLICT (application_id, client_id) DO UPDATE
       SET revision = nextval('app_client_lifecycle_revision_seq'), changed_at = EXCLUDED.changed_at
    RETURNING application_id, revision
)
SELECT r.application_id, a.code AS application_code, r.revision
  FROM raised r
  JOIN app_applications a ON a.id = r.application_id
 ORDER BY r.application_id;
