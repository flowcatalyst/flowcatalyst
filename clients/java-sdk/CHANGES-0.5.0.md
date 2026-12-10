# Java SDK 0.5.0

Changes since `java-sdk/v0.4.0`. Sources of truth: `api/openapi.lock.json`, `docs/wire-contract.md`,
the framework's write-path contract (section 7).

## Subscription and connection states

Behaviour change on a platform with the 2026-12-10 states: `subscriptions().pause(id)` now holds the
subscription. Dispatch jobs are still created for its events and wait, pending, until `resume(id)`.
What pause did before (no jobs are made) is now `disable(id)`, and the platform migrates existing
PAUSED subscriptions to DISABLED.

Additive: `subscriptions().disable(id)` / `enable(id)` (void) and `connections().disable(id)` /
`enable(id)` (return the `ConnectionResponse`, like `pause` / `activate`). A DISABLED connection's
subscriptions create no jobs, and a new dispatch job naming it is refused with 409
`CONNECTION_DISABLED`. `resume` refuses a DISABLED subscription (`SUBSCRIPTION_DISABLED`), `enable` a
PAUSED one (`SUBSCRIPTION_PAUSED`); likewise `activate` / `enable` on connections
(`CONNECTION_DISABLED`, `CONNECTION_PAUSED`). A subscription's or connection's `status` (a string)
may now be `DISABLED`, and `UpdateConnectionRequest.status` accepts it. Needs a platform with these
routes.

## Delivery context data

Additive: `Delivery` gains `contextData()` (`List<Delivery.ContextEntry>`, the envelope's
`contextData` in the order sent, never null: empty when absent, as from a platform older than
2026-12-10) and `contextValue(key)` (`Optional<String>`, the first entry's value). The old
twelve-argument constructor stays and gives an empty list. A malformed `contextData` throws
`DeliveryParseException` `INVALID_FIELD`.

## `_platform` names no client

Behaviour change: `CreateEventDto` and `CreateAuditLogDto` leave `clientCode` out of the payload when
it is `OutboxManager.PLATFORM_CLIENT_CODE` (`_platform`), as dispatch jobs and pushes already did. It
is no client's identifier, and the platform skipped or refused such rows. The outbox conformance
vectors are the framework's again.

## Synthetic users

Additive, in the generated models: `CreateUserRequest` gains `synthetic` and `generatePassword`,
`PrincipalResponse` gains `synthetic` and `generatedPassword` (set only on a create that asked for
one; shown once, never log it), and `ResetPasswordRequest` gains `generatePassword` with
`newPassword` no longer required. Not yet in the hand-written resource: `principals().resetPassword`
still answers `StatusChangeResponse`, which has no generated password, and `Filters` has no
`synthetic` filter.
