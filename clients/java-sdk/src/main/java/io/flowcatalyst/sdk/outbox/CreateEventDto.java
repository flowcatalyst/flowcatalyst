package io.flowcatalyst.sdk.outbox;

import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import io.flowcatalyst.sdk.http.Json;
import tools.jackson.databind.JsonNode;
import tools.jackson.databind.ObjectMapper;
import tools.jackson.databind.node.NullNode;

/**
 * DTO for creating an event in the outbox. Immutable builder — all
 * {@code with*} methods return a new instance.
 *
 * <pre>{@code
 * var event = CreateEventDto
 *         .create("orders:sales:order:created", Map.of("orderId", "123"))
 *         .withSource("order-service")
 *         .withCorrelationId("corr-456");
 * }</pre>
 */
public final class CreateEventDto {

    /** A context-data key/value pair. */
    public record ContextEntry(String key, String value) {}

    private final String type;
    /* The event data as a JSON tree, snapshotted when the DTO is created. */
    private final JsonNode data;
    private final String source;
    private final String subject;
    private final String correlationId;
    private final String causationId;
    private final String deduplicationId;
    private final String messageGroup;
    /* FlowCatalyst client (by code) this event belongs to; resolved to a client_id at ingest. */
    private final String clientCode;
    private final List<ContextEntry> contextData;
    private final Map<String, String> headers;

    private CreateEventDto(
            String type,
            JsonNode data,
            String source,
            String subject,
            String correlationId,
            String causationId,
            String deduplicationId,
            String messageGroup,
            String clientCode,
            List<ContextEntry> contextData,
            Map<String, String> headers) {
        this.type = type;
        this.data = data;
        this.source = source;
        this.subject = subject;
        this.correlationId = correlationId;
        this.causationId = causationId;
        this.deduplicationId = deduplicationId;
        this.messageGroup = messageGroup;
        this.clientCode = clientCode;
        this.contextData = contextData;
        this.headers = headers;
    }

    private static final ObjectMapper DATA_MAPPER = Json.newMapper();

    /**
     * An event whose data is a JSON object (the common case). Same as
     * {@link #create(String, Object)}; kept so callers compiled against the
     * {@code Map} signature keep linking.
     *
     * @param type fully qualified {@code application:subdomain:aggregate:action}
     *             event type; bare codes are rejected
     */
    public static CreateEventDto create(String type, Map<String, Object> data) {
        return create(type, (Object) data);
    }

    /**
     * An event whose data is any JSON value: a {@code Map}, {@code List}, record or other
     * POJO Jackson can serialise, a {@link JsonNode}, a {@code String}, a number, a boolean,
     * or {@code null}.
     *
     * <p>A {@code String} is a JSON string value, <em>not</em> pre-serialised JSON (unlike the
     * Laravel SDK, where a PHP string is JSON text). To send JSON you already hold as text, pass
     * {@code mapper.readTree(json)}. The data is snapshotted here: later changes to a passed
     * {@code Map} or {@code List} are not seen.
     *
     * <p>Wire form: data that serialises to a JSON object or array is written as a string
     * holding the serialised JSON (the platform unwraps it at ingest); a string, number,
     * boolean or null is written as the JSON value itself. Known cost: the platform also
     * unwraps a {@code String} whose text is a JSON object or array, so such a string
     * arrives as the object (wrap it in an object to deliver it as text).
     *
     * @param type fully qualified {@code application:subdomain:aggregate:action}
     *             event type; bare codes are rejected
     * @throws IllegalArgumentException if the type is not qualified, the data cannot be
     *         serialised to JSON, or it holds a non-finite number (NaN, Infinity)
     */
    public static CreateEventDto create(String type, Object data) {
        QualifiedCode.assertQualified(type, "Event type");
        return new CreateEventDto(
                type, toTree(data), null, null, null, null, null, null, null, List.of(), Map.of());
    }

    private static JsonNode toTree(Object data) {
        JsonNode tree;
        try {
            tree = data instanceof JsonNode node ? node.deepCopy() : DATA_MAPPER.valueToTree(data);
        } catch (tools.jackson.core.JacksonException | IllegalArgumentException e) {
            throw new IllegalArgumentException("Event data is not serializable to JSON", e);
        }
        if (tree == null || tree.isMissingNode()) {
            return NullNode.getInstance();
        }
        assertFinite(tree);
        return tree;
    }

    private static void assertFinite(JsonNode node) {
        if (node.isFloatingPointNumber() && !Double.isFinite(node.doubleValue())) {
            throw new IllegalArgumentException("Event data holds a non-finite number (NaN or Infinity), which JSON cannot carry");
        }
        for (JsonNode child : node.values()) {
            assertFinite(child);
        }
    }

    public CreateEventDto withSource(String source) {
        return new CreateEventDto(type, data, source, subject, correlationId, causationId,
                deduplicationId, messageGroup, clientCode, contextData, headers);
    }

    public CreateEventDto withSubject(String subject) {
        return new CreateEventDto(type, data, source, subject, correlationId, causationId,
                deduplicationId, messageGroup, clientCode, contextData, headers);
    }

    public CreateEventDto withCorrelationId(String correlationId) {
        return new CreateEventDto(type, data, source, subject, correlationId, causationId,
                deduplicationId, messageGroup, clientCode, contextData, headers);
    }

    public CreateEventDto withCausationId(String causationId) {
        return new CreateEventDto(type, data, source, subject, correlationId, causationId,
                deduplicationId, messageGroup, clientCode, contextData, headers);
    }

    public CreateEventDto withDeduplicationId(String deduplicationId) {
        return new CreateEventDto(type, data, source, subject, correlationId, causationId,
                deduplicationId, messageGroup, clientCode, contextData, headers);
    }

    public CreateEventDto withMessageGroup(String messageGroup) {
        return new CreateEventDto(type, data, source, subject, correlationId, causationId,
                deduplicationId, messageGroup, clientCode, contextData, headers);
    }

    /**
     * Set the FlowCatalyst client (by code) this event belongs to. {@link
     * OutboxManager#PLATFORM_CLIENT_CODE} names no client: the payload leaves it out and the
     * credential decides.
     */
    public CreateEventDto withClientCode(String clientCode) {
        return new CreateEventDto(type, data, source, subject, correlationId, causationId,
                deduplicationId, messageGroup, clientCode, contextData, headers);
    }

    /** Merge additional headers (existing keys are overwritten). */
    public CreateEventDto withHeaders(Map<String, String> extra) {
        Map<String, String> merged = new LinkedHashMap<>(headers);
        merged.putAll(extra);
        return new CreateEventDto(type, data, source, subject, correlationId, causationId,
                deduplicationId, messageGroup, clientCode, contextData, Map.copyOf(merged));
    }

    /** Append context-data entries. */
    public CreateEventDto withContextData(List<ContextEntry> extra) {
        List<ContextEntry> merged = new ArrayList<>(contextData);
        merged.addAll(extra);
        return new CreateEventDto(type, data, source, subject, correlationId, causationId,
                deduplicationId, messageGroup, clientCode, List.copyOf(merged), headers);
    }

    public String messageGroup() {
        return messageGroup;
    }

    public Map<String, String> headers() {
        return headers;
    }

    /**
     * Build the event payload for the outbox (nulls omitted). An object or array
     * {@code data} is embedded once as a JSON string (the framework's writer and the
     * conformance vectors do the same; the platform stores the value it holds, F13);
     * a scalar or null is embedded as the value itself. A blank
     * {@code source} is left out (the platform defaults it to the type's
     * {@code application:subdomain}), and without a {@code deduplicationId} the
     * row id is used, so a batch the outbox processor sends again after a lost
     * response does not create a second event.
     */
    Map<String, Object> toPayload(tools.jackson.databind.ObjectMapper mapper, String rowId) {
        Map<String, Object> payload = new LinkedHashMap<>();
        payload.put("specVersion", "1.0");
        payload.put("type", type);
        putIfNotNull(payload, "source", source == null || source.isBlank() ? null : source);
        putIfNotNull(payload, "subject", subject);
        try {
            // An object or array is one encoded JSON string (the platform unwraps only those); a
            // scalar or null goes in as the value itself, as an encoded scalar would arrive quoted.
            payload.put("data", data.isObject() || data.isArray() ? mapper.writeValueAsString(data) : data);
        } catch (tools.jackson.core.JacksonException e) {
            throw new IllegalArgumentException("Event data is not serializable to JSON", e);
        }
        putIfNotNull(payload, "correlationId", correlationId);
        putIfNotNull(payload, "causationId", causationId);
        putIfNotNull(payload, "deduplicationId",
                deduplicationId == null || deduplicationId.isBlank() ? rowId : deduplicationId);
        putIfNotNull(payload, "messageGroup", messageGroup);
        // The platform's own context names no client (write-path contract section 7):
        // "_platform" is no client's identifier, so it is left out.
        putIfNotNull(payload, "clientCode",
                OutboxManager.PLATFORM_CLIENT_CODE.equals(clientCode) ? null : clientCode);
        if (!contextData.isEmpty()) {
            payload.put("contextData", contextData);
        }
        return payload;
    }

    private static void putIfNotNull(Map<String, Object> map, String key, Object value) {
        if (value != null) map.put(key, value);
    }
}
