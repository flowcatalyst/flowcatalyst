package io.flowcatalyst.sdk.webhook;

import io.flowcatalyst.sdk.http.Json;
import io.flowcatalyst.sdk.webhook.DeliveryParseException.Code;
import java.nio.charset.StandardCharsets;
import java.time.Instant;
import java.time.format.DateTimeParseException;
import java.util.ArrayList;
import java.util.List;
import java.util.Optional;
import tools.jackson.core.JacksonException;
import tools.jackson.core.type.TypeReference;
import tools.jackson.databind.JavaType;
import tools.jackson.databind.JsonNode;
import tools.jackson.databind.ObjectMapper;

/**
 * The body FlowCatalyst POSTs to a webhook target: a delivery envelope around the event (or
 * dispatch job) payload. Verify the signature first ({@link WebhookSignature}), then parse the
 * same raw bytes:
 *
 * <pre>{@code
 * WebhookSignature.verify(raw, sig, ts, secret);
 * Delivery<OrderPlaced> d = Delivery.parse(raw, OrderPlaced.class);
 * if (alreadyProcessed(d.id())) return;   // id is the idempotency key
 * }</pre>
 *
 * <p>This is not for a data-only subscription: its body is the raw payload with no envelope.
 *
 * <p>Optional members are {@code null} when absent or JSON null, except {@code contextData}, which
 * is an empty list then. Unknown members are ignored.
 *
 * @param id              the dispatch job id; the same on every retry, so it is the idempotency key
 * @param type            the event type code
 * @param attemptNumber   1 on the first delivery, then 2, 3, ...
 * @param time            when the job was created (RFC 3339 UTC, millisecond precision on the wire)
 * @param dataContentType content type of the payload, when recorded
 * @param source          the event source
 * @param subject         the event subject
 * @param correlationId   correlation id
 * @param messageGroup    ordering group
 * @param clientId        the client (tenant) id, absent for platform-scoped jobs
 * @param clientCode      the client's identifier slug, absent when the client did not resolve
 * @param contextData     the event's context data: the key/value entries its producer attached (for
 *                        a dispatch job created directly, the job's metadata), in the order sent; a
 *                        key may repeat. Never {@code null}: empty when the envelope has none,
 *                        including from a platform older than 2026-12-10. See {@link #contextValue}.
 * @param data            the payload; any JSON value. When the stored payload was not valid
 *                        JSON, the platform sends it as a string. {@code null} when absent or null.
 */
public record Delivery<T>(
        String id,
        String type,
        int attemptNumber,
        Instant time,
        String dataContentType,
        String source,
        String subject,
        String correlationId,
        String messageGroup,
        String clientId,
        String clientCode,
        List<ContextEntry> contextData,
        T data) {

    private static final ObjectMapper MAPPER = Json.newMapper();

    /** One key/value entry of a delivery's {@code contextData}. */
    public record ContextEntry(String key, String value) {}

    /** The canonical constructor; a {@code null} {@code contextData} becomes an empty list. */
    public Delivery {
        contextData = contextData == null ? List.of() : List.copyOf(contextData);
    }

    /**
     * The constructor before {@code contextData} existed, kept so code that builds a delivery (a
     * test, say) still compiles; {@code contextData} is empty.
     */
    public Delivery(
            String id,
            String type,
            int attemptNumber,
            Instant time,
            String dataContentType,
            String source,
            String subject,
            String correlationId,
            String messageGroup,
            String clientId,
            String clientCode,
            T data) {
        this(id, type, attemptNumber, time, dataContentType, source, subject, correlationId, messageGroup,
                clientId, clientCode, List.of(), data);
    }

    /** The value of the first {@code contextData} entry named {@code key}, if there is one. */
    public Optional<String> contextValue(String key) {
        for (ContextEntry e : contextData) {
            if (e.key().equals(key)) {
                return Optional.of(e.value());
            }
        }
        return Optional.empty();
    }

    /** Parse with {@code data} left as a JSON tree. */
    public static Delivery<JsonNode> parse(byte[] rawBody) {
        return parse(rawBody, JsonNode.class);
    }

    /** Parse with {@code data} converted to {@code dataType}. */
    public static <T> Delivery<T> parse(byte[] rawBody, Class<T> dataType) {
        return parse(rawBody, MAPPER.constructType(dataType));
    }

    /** Parse with {@code data} converted to a generic type, e.g. {@code new TypeReference<List<Line>>() {}}. */
    public static <T> Delivery<T> parse(byte[] rawBody, TypeReference<T> dataType) {
        return parse(rawBody, MAPPER.constructType(dataType));
    }

    /** Parse with {@code data} converted to {@code dataType}. */
    public static <T> Delivery<T> parse(byte[] rawBody, JavaType dataType) {
        if (rawBody == null) {
            throw new DeliveryParseException(Code.NOT_JSON, "Delivery body is empty.");
        }
        JsonNode root;
        try {
            root = MAPPER.readTree(rawBody);
        } catch (JacksonException e) {
            throw new DeliveryParseException(Code.NOT_JSON, "Delivery body is not JSON.", e);
        }
        if (root == null || root.isMissingNode()) {
            throw new DeliveryParseException(Code.NOT_JSON, "Delivery body is empty.");
        }
        if (!root.isObject()) {
            throw new DeliveryParseException(Code.NOT_OBJECT, "Delivery body is not a JSON object.");
        }
        JsonNode idNode = root.get("id");
        if (idNode == null || !idNode.isString()) {
            throw new DeliveryParseException(Code.MISSING_ID, "Delivery has no string 'id'.");
        }
        JsonNode typeNode = root.get("type");
        if (typeNode == null || !typeNode.isString()) {
            throw new DeliveryParseException(Code.MISSING_TYPE, "Delivery has no string 'type'.");
        }
        JsonNode attempt = root.get("attemptNumber");
        if (attempt == null || !attempt.isIntegralNumber() || !attempt.canConvertToInt()) {
            throw new DeliveryParseException(Code.INVALID_ATTEMPT_NUMBER,
                    "Delivery 'attemptNumber' is missing or not an integer.");
        }
        Instant time = null;
        String timeText = optionalString(root, "time");
        if (timeText != null) {
            try {
                time = Instant.parse(timeText);
            } catch (DateTimeParseException e) {
                throw new DeliveryParseException(Code.INVALID_FIELD,
                        "Delivery 'time' is not an RFC 3339 timestamp: " + timeText, e);
            }
        }
        T data = null;
        JsonNode dataNode = root.get("data");
        if (dataNode != null && !dataNode.isNull()) {
            try {
                data = MAPPER.treeToValue(dataNode, dataType);
            } catch (JacksonException | IllegalArgumentException e) {
                throw new DeliveryParseException(Code.INVALID_DATA,
                        "Delivery 'data' cannot be converted to " + dataType + ".", e);
            }
        }
        return new Delivery<>(
                idNode.asString(),
                typeNode.asString(),
                attempt.intValue(),
                time,
                optionalString(root, "dataContentType"),
                optionalString(root, "source"),
                optionalString(root, "subject"),
                optionalString(root, "correlationId"),
                optionalString(root, "messageGroup"),
                optionalString(root, "clientId"),
                optionalString(root, "clientCode"),
                contextData(root),
                data);
    }

    /** As {@link #parse(byte[])}, for a body held as a UTF-8 string. */
    public static Delivery<JsonNode> parse(String rawBody) {
        return parse(bytes(rawBody));
    }

    /** As {@link #parse(byte[], Class)}, for a body held as a UTF-8 string. */
    public static <T> Delivery<T> parse(String rawBody, Class<T> dataType) {
        return parse(bytes(rawBody), dataType);
    }

    /** As {@link #parse(byte[], TypeReference)}, for a body held as a UTF-8 string. */
    public static <T> Delivery<T> parse(String rawBody, TypeReference<T> dataType) {
        return parse(bytes(rawBody), dataType);
    }

    private static byte[] bytes(String s) {
        return s == null ? null : s.getBytes(StandardCharsets.UTF_8);
    }

    private static List<ContextEntry> contextData(JsonNode root) {
        JsonNode n = root.get("contextData");
        if (n == null || n.isNull()) {
            return List.of();
        }
        if (!n.isArray()) {
            throw new DeliveryParseException(Code.INVALID_FIELD, "Delivery 'contextData' is not a list.");
        }
        List<ContextEntry> out = new ArrayList<>(n.size());
        for (JsonNode e : n) {
            JsonNode key = e.get("key");
            JsonNode value = e.get("value");
            if (!e.isObject() || key == null || !key.isString() || value == null || !value.isString()) {
                throw new DeliveryParseException(Code.INVALID_FIELD,
                        "Delivery 'contextData' entries must be objects with a string 'key' and 'value'.");
            }
            out.add(new ContextEntry(key.asString(), value.asString()));
        }
        return out;
    }

    private static String optionalString(JsonNode root, String name) {
        JsonNode n = root.get(name);
        if (n == null || n.isNull()) {
            return null;
        }
        if (!n.isString()) {
            throw new DeliveryParseException(Code.INVALID_FIELD, "Delivery '" + name + "' is not a string.");
        }
        return n.asString();
    }
}
