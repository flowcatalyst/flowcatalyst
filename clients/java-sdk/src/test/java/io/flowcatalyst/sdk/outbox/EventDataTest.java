package io.flowcatalyst.sdk.outbox;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import tools.jackson.databind.JsonNode;
import tools.jackson.databind.ObjectMapper;

/** Event data may be any JSON value; objects and arrays stay encoded, scalars are the value itself. */
class EventDataTest {

    private static final ObjectMapper MAPPER = new ObjectMapper();
    private static final String TYPE = "orders:sales:order:created";

    public static class Broken {
        public String getX() {
            throw new IllegalStateException("boom");
        }
    }

    record Order(String id, int qty) {}

    private static JsonNode data(Object data) {
        var driver = new OutboxManagerTest.CapturingDriver();
        new OutboxManager(driver, "clt_1").createEvent(CreateEventDto.create(TYPE, data));
        return MAPPER.readTree(driver.inserted.getFirst().payload()).get("data");
    }

    private static void assertEncoded(String expectedJson, JsonNode data) {
        assertTrue(data.isString(), "expected an encoded string, got " + data);
        assertEquals(expectedJson, data.asString());
    }

    @Test
    void stringIsAStringValueNotEncoded() {
        JsonNode d = data("hello");
        assertTrue(d.isString());
        assertEquals("hello", d.asString());
    }

    @Test
    void numberAndBooleanAreTheValueItself() {
        assertEquals(42, data(42).intValue());
        assertTrue(data(42).isIntegralNumber());
        assertTrue(data(true).isBoolean());
        assertTrue(data(true).booleanValue());
    }

    @Test
    void nullIsJsonNull() {
        var driver = new OutboxManagerTest.CapturingDriver();
        new OutboxManager(driver, "clt_1").createEvent(CreateEventDto.create(TYPE, (Object) null));
        assertTrue(driver.inserted.getFirst().payload().contains("\"data\":null"), driver.inserted.getFirst().payload());
        assertTrue(MAPPER.readTree(driver.inserted.getFirst().payload()).get("data").isNull());
    }

    @Test
    void listIsEncoded() {
        assertEncoded("[1,\"a\"]", data(List.of(1, "a")));
    }

    @Test
    void mapIsEncoded() {
        assertEncoded("{\"orderId\":\"o1\"}", data(Map.of("orderId", "o1")));
        var m = new LinkedHashMap<String, Object>();
        m.put("a", 1);
        assertEncoded("{\"a\":1}", data(m));
    }

    @Test
    void recordIsEncoded() {
        assertEncoded("{\"id\":\"o1\",\"qty\":2}", data(new Order("o1", 2)));
    }

    @Test
    void jsonNodeObjectIsEncodedAndScalarIsNot() {
        assertEncoded("{\"x\":1}", data(MAPPER.readTree("{\"x\":1}")));
        assertEncoded("[1]", data(MAPPER.readTree("[1]")));
        JsonNode s = data(MAPPER.readTree("\"txt\""));
        assertTrue(s.isString());
        assertEquals("txt", s.asString());
        assertEquals(7, data(MAPPER.readTree("7")).intValue());
    }

    @Test
    void mapOverloadStillResolves() {
        Map<String, Object> m = Map.of("k", "v");
        var driver = new OutboxManagerTest.CapturingDriver();
        new OutboxManager(driver, "clt_1").createEvent(CreateEventDto.create(TYPE, m));
        assertEncoded("{\"k\":\"v\"}", MAPPER.readTree(driver.inserted.getFirst().payload()).get("data"));
    }

    @Test
    void nonFiniteNumbersAreRejectedAtCreation() {
        assertThrows(IllegalArgumentException.class, () -> CreateEventDto.create(TYPE, Double.NaN));
        assertThrows(IllegalArgumentException.class, () -> CreateEventDto.create(TYPE, Map.of("x", Double.POSITIVE_INFINITY)));
        assertThrows(IllegalArgumentException.class, () -> CreateEventDto.create(TYPE, List.of(1.0, Float.NaN)));
    }

    @Test
    void unserialisableValuesAreRejectedAtCreation() {
        assertThrows(IllegalArgumentException.class, () -> CreateEventDto.create(TYPE, new Broken()));
    }
}
