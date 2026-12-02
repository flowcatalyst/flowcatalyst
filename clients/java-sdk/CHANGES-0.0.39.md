# Java SDK 0.0.39 (unreleased)

## Outbox event data: any JSON value

`CreateEventDto.create(String, Object)` accepts any JSON value (Map, List, record/POJO, `JsonNode`,
String, number, boolean, null). `create(String, Map<String, Object>)` stays and delegates. Objects and
arrays keep the encoded-string form; strings, numbers, booleans and null are written as the value
itself. A String is a string value, not pre-serialised JSON. Data is validated and snapshotted at
creation: unserialisable values and NaN/Infinity throw `IllegalArgumentException` there.

## Typed delivery envelope

`io.flowcatalyst.sdk.webhook.Delivery<T>` with `Delivery.parse(...)` overloads (byte[] and String;
`JsonNode`, `Class`, `TypeReference`, `JavaType` data) and the unchecked `DeliveryParseException`
(`code()`: NOT_JSON, NOT_OBJECT, MISSING_ID, MISSING_TYPE, INVALID_ATTEMPT_NUMBER, INVALID_FIELD,
INVALID_DATA).
