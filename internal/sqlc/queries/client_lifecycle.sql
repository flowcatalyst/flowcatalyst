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
       COALESCE(r.revision, 0)::bigint AS revision
  FROM app_client_configs cc
  JOIN tnt_clients c ON c.id = cc.client_id
  LEFT JOIN app_client_lifecycle_revisions r
         ON r.application_id = cc.application_id AND r.client_id = cc.client_id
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
       COALESCE(r.revision, 0)::bigint AS revision
  FROM app_client_configs cc
  JOIN tnt_clients c ON c.id = cc.client_id
  LEFT JOIN app_client_lifecycle_revisions r
         ON r.application_id = cc.application_id AND r.client_id = cc.client_id
 WHERE cc.application_id = @application_id
   AND cc.client_id = @client_id;
