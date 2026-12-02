package io.flowcatalyst.sdk.webhook;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import io.flowcatalyst.sdk.webhook.DeliveryParseException.Code;
import java.io.IOException;
import java.time.Instant;
import java.util.List;
import org.junit.jupiter.api.Test;
import tools.jackson.core.type.TypeReference;
import tools.jackson.databind.JsonNode;

class DeliveryTest {

    record Line(String sku, int quantity, double unitPrice) {}

    record Order(String orderId, String status, double total, List<Line> lines, boolean express) {}

    private static byte[] golden() throws IOException {
        try (var in = DeliveryTest.class.getResourceAsStream("/webhook/delivery-body.json")) {
            return in.readAllBytes();
        }
    }

    private static DeliveryParseException fails(String body) {
        return assertThrows(DeliveryParseException.class, () -> Delivery.parse(body));
    }

    @Test
    void fullBodyIntoARecord() throws IOException {
        Delivery<Order> d = Delivery.parse(golden(), Order.class);
        assertEquals("0J0QNBQ5D4XKA", d.id());
        assertEquals("orders:sales:order:placed", d.type());
        assertEquals(1, d.attemptNumber());
        assertEquals(Instant.parse("2026-03-14T09:30:00.000Z"), d.time());
        assertEquals("application/json", d.dataContentType());
        assertEquals("orders:sales", d.source());
        assertEquals("sales.order.ord_0HZXEQ5Y8JY5Z", d.subject());
        assertEquals("sales:order:ord_0HZXEQ5Y8JY5Z", d.messageGroup());
        assertEquals("clt_0HZXEQ5Y8JY5Z", d.clientId());
        assertEquals("acme", d.clientCode());
        assertNull(d.correlationId());
        assertEquals("PLACED", d.data().status());
        assertEquals(129.95, d.data().total());
        assertEquals("SKU-42", d.data().lines().getFirst().sku());
        assertTrue(d.data().express());
    }

    @Test
    void fullBodyAsTree() throws IOException {
        Delivery<JsonNode> d = Delivery.parse(golden());
        assertTrue(d.data().isObject());
        assertEquals("PLACED", d.data().get("status").asString());
    }

    @Test
    void genericDataType() {
        Delivery<List<Line>> d = Delivery.parse(
                "{\"id\":\"a\",\"type\":\"t\",\"attemptNumber\":2,\"data\":[{\"sku\":\"s\",\"quantity\":1,\"unitPrice\":2.5}]}",
                new TypeReference<List<Line>>() {});
        assertEquals(new Line("s", 1, 2.5), d.data().getFirst());
        assertEquals(2, d.attemptNumber());
    }

    @Test
    void minimalBody() {
        Delivery<JsonNode> d = Delivery.parse("{\"id\":\"a\",\"type\":\"t\",\"attemptNumber\":1}");
        assertEquals("a", d.id());
        assertNull(d.time());
        assertNull(d.source());
        assertNull(d.clientId());
        assertNull(d.data());
    }

    @Test
    void nullsAreAbsent() {
        Delivery<JsonNode> d = Delivery.parse("{\"id\":\"a\",\"type\":\"t\",\"attemptNumber\":1,\"time\":null,"
                + "\"source\":null,\"subject\":null,\"clientId\":null,\"clientCode\":null,\"data\":null}");
        assertNull(d.time());
        assertNull(d.source());
        assertNull(d.clientCode());
        assertNull(d.data());
    }

    @Test
    void unknownMembersAreIgnored() {
        Delivery<JsonNode> d = Delivery.parse("{\"id\":\"a\",\"type\":\"t\",\"attemptNumber\":1,\"future\":{\"x\":1}}");
        assertEquals("a", d.id());
    }

    @Test
    void dataMayBeAnyJsonValue() {
        assertEquals("not json", Delivery.parse("{\"id\":\"a\",\"type\":\"t\",\"attemptNumber\":1,\"data\":\"not json\"}",
                String.class).data());
        assertEquals(42, Delivery.parse("{\"id\":\"a\",\"type\":\"t\",\"attemptNumber\":1,\"data\":42}",
                Integer.class).data());
        assertTrue(Delivery.parse("{\"id\":\"a\",\"type\":\"t\",\"attemptNumber\":1,\"data\":[1]}").data().isArray());
    }

    @Test
    void errors() {
        assertEquals(Code.NOT_JSON, fails("not json").code());
        assertEquals(Code.NOT_JSON, fails("").code());
        assertEquals(Code.NOT_JSON, assertThrows(DeliveryParseException.class, () -> Delivery.parse((byte[]) null)).code());
        assertEquals(Code.NOT_OBJECT, fails("[1]").code());
        assertEquals(Code.NOT_OBJECT, fails("\"x\"").code());
        assertEquals(Code.MISSING_ID, fails("{\"type\":\"t\",\"attemptNumber\":1}").code());
        assertEquals(Code.MISSING_ID, fails("{\"id\":7,\"type\":\"t\",\"attemptNumber\":1}").code());
        assertEquals(Code.MISSING_ID, fails("{\"id\":null,\"type\":\"t\",\"attemptNumber\":1}").code());
        assertEquals(Code.MISSING_TYPE, fails("{\"id\":\"a\",\"attemptNumber\":1}").code());
        assertEquals(Code.MISSING_TYPE, fails("{\"id\":\"a\",\"type\":1,\"attemptNumber\":1}").code());
        assertEquals(Code.INVALID_ATTEMPT_NUMBER, fails("{\"id\":\"a\",\"type\":\"t\"}").code());
        assertEquals(Code.INVALID_ATTEMPT_NUMBER, fails("{\"id\":\"a\",\"type\":\"t\",\"attemptNumber\":\"1\"}").code());
        assertEquals(Code.INVALID_ATTEMPT_NUMBER, fails("{\"id\":\"a\",\"type\":\"t\",\"attemptNumber\":1.5}").code());
        assertEquals(Code.INVALID_FIELD, fails("{\"id\":\"a\",\"type\":\"t\",\"attemptNumber\":1,\"time\":\"yesterday\"}").code());
        assertEquals(Code.INVALID_FIELD, fails("{\"id\":\"a\",\"type\":\"t\",\"attemptNumber\":1,\"source\":5}").code());
        var bad = assertThrows(DeliveryParseException.class, () -> Delivery.parse(
                "{\"id\":\"a\",\"type\":\"t\",\"attemptNumber\":1,\"data\":{\"quantity\":\"many\"}}", Line.class));
        assertEquals(Code.INVALID_DATA, bad.code());
    }
}
