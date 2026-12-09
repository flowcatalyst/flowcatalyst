package io.flowcatalyst.sdk.sync;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import io.flowcatalyst.sdk.FlowCatalystClient;
import io.flowcatalyst.sdk.StubServer;
import io.flowcatalyst.sdk.error.FlowCatalystException;
import io.flowcatalyst.sdk.error.SdkError;
import io.flowcatalyst.sdk.sync.Definitions.DefinitionSet;
import io.flowcatalyst.sdk.sync.SyncResult.Category;
import java.util.List;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import tools.jackson.databind.JsonNode;
import tools.jackson.databind.ObjectMapper;

class SearchableKeysSyncTest {

    private static final ObjectMapper MAPPER = new ObjectMapper();
    private static final String KEYS_PATH = "/api/applications/acme/searchable-keys/sync";
    private static final String EVENT_TYPES_PATH = "/api/applications/acme/event-types/sync";
    private static final String KEYS_OK =
            "{\"applicationCode\":\"acme\",\"created\":2,\"updated\":0,\"deleted\":1,"
                    + "\"unchanged\":0,\"syncedCodes\":[\"order\",\"shipment\"]}";
    private static final String EVENT_TYPES_OK =
            "{\"applicationCode\":\"acme\",\"created\":1,\"updated\":0,\"deleted\":0,"
                    + "\"syncedCodes\":[\"acme:sales:order:created\"]}";

    private StubServer server;

    @BeforeEach
    void setUp() throws Exception {
        server = new StubServer();
        server.stubToken("tok");
    }

    @AfterEach
    void tearDown() {
        server.close();
    }

    private FlowCatalystClient client() {
        return FlowCatalystClient.builder()
                .baseUrl(server.baseUrl())
                .clientCredentials("id", "secret")
                .build();
    }

    private List<StubServer.Recorded> syncCalls() {
        return server.requests.stream().filter(r -> r.pathAndQuery().contains("/sync")).toList();
    }

    @Test
    void sendsTheKeysWithTheOptionsRemoveUnlistedAndReportsTheCounts() throws Exception {
        server.on("POST", KEYS_PATH, 200, KEYS_OK);
        DefinitionSet set = DefinitionSet.define("acme")
                .withSearchableKeys(List.of("order", "shipment"));

        SyncResult result = client().definitions().sync(set, SyncOptions.removingUnlisted());

        List<StubServer.Recorded> calls = syncCalls();
        assertEquals(1, calls.size());
        assertEquals("POST", calls.get(0).method());
        assertEquals(KEYS_PATH + "?removeUnlisted=true", calls.get(0).pathAndQuery());
        JsonNode body = MAPPER.readTree(calls.get(0).body());
        assertEquals(List.of("order", "shipment"),
                body.get("keys").valueStream().map(JsonNode::asString).toList());

        Category.Synced synced = assertInstanceOf(Category.Synced.class, result.searchableKeys());
        assertEquals(2, synced.created());
        assertEquals(1, synced.deleted());
        assertEquals(List.of("order", "shipment"), synced.syncedCodes());
    }

    @Test
    void removeUnlistedFalseIsSentAsFalse() {
        server.on("POST", KEYS_PATH, 200, KEYS_OK);
        client().definitions().sync(
                DefinitionSet.define("acme").withSearchableKeys(List.of("order")),
                SyncOptions.defaults());
        assertEquals(KEYS_PATH + "?removeUnlisted=false", syncCalls().get(0).pathAndQuery());
    }

    @Test
    void noKeysMeansNoRequest() {
        SyncResult result = client().definitions().sync(
                DefinitionSet.define("acme"), SyncOptions.removingUnlisted());
        assertEquals(0, syncCalls().size());
        assertEquals(Category.SKIPPED, result.searchableKeys());
    }

    @Test
    void theCategoryTurnedOffMeansNoRequest() {
        SyncResult result = client().definitions().sync(
                DefinitionSet.define("acme").withSearchableKeys(List.of("order")),
                SyncOptions.removingUnlisted().skipping(SyncOptions.SyncCategory.SEARCHABLE_KEYS));
        assertEquals(0, syncCalls().size());
        assertEquals(Category.SKIPPED, result.searchableKeys());
    }

    @Test
    void duplicatedKeysAreSentOnce() throws Exception {
        server.on("POST", KEYS_PATH, 200, KEYS_OK);
        client().definitions().sync(
                DefinitionSet.define("acme")
                        .withSearchableKeys(List.of("order", "shipment", "order"))
                        .withSearchableKeys(List.of("shipment")),
                SyncOptions.defaults());
        JsonNode body = MAPPER.readTree(syncCalls().get(0).body());
        assertEquals(List.of("order", "shipment"),
                body.get("keys").valueStream().map(JsonNode::asString).toList());
    }

    @Test
    void duplicatedKeysAcrossGroupedSetsAreSentOnce() throws Exception {
        server.on("POST", KEYS_PATH, 200, KEYS_OK);
        client().definitions().syncGrouped(List.of(
                DefinitionSet.define("acme").withSearchableKeys(List.of("order")),
                DefinitionSet.define("acme").withSearchableKeys(List.of("order", "shipment"))));
        assertEquals(1, syncCalls().size());
        JsonNode body = MAPPER.readTree(syncCalls().get(0).body());
        assertEquals(List.of("order", "shipment"),
                body.get("keys").valueStream().map(JsonNode::asString).toList());
    }

    @Test
    void failuresSurfaceLikeAnEventTypesFailure() {
        int[] current = new int[1];
        server.on("POST", EVENT_TYPES_PATH,
                r -> StubServer.Reply.json(current[0], "{\"title\":\"boom\"}"));
        server.on("POST", KEYS_PATH,
                r -> StubServer.Reply.json(current[0], "{\"title\":\"boom\"}"));
        server.on("POST", "/api/applications/acme/dispatch-pools/sync", 200, EVENT_TYPES_OK);
        for (int status : new int[] {400, 404, 500}) {
            current[0] = status;
            server.requests.clear();

            FlowCatalystException eventTypes = assertThrows(FlowCatalystException.class, () ->
                    client().definitions().sync(DefinitionSet.define("acme").withEventTypes(
                            List.of(Definitions.EventType.of("acme:sales:order:created", "Created")))));
            FlowCatalystException keys = assertThrows(FlowCatalystException.class, () ->
                    client().definitions().sync(DefinitionSet.define("acme")
                            .withSearchableKeys(List.of("order"))
                            .withDispatchPools(List.of(Definitions.DispatchPool.of("p", "P")))));

            assertEquals(eventTypes.error().getClass(), keys.error().getClass(), "status " + status);
            if (keys.error() instanceof SdkError.HttpStatus http) {
                assertEquals(status, http.status());
                assertEquals(((SdkError.HttpStatus) eventTypes.error()).status(), http.status());
            }
            assertTrue(syncCalls().stream()
                    .noneMatch(c -> c.pathAndQuery().contains("dispatch-pools")),
                    "a failed keys step stops the sync, as a failed event types step does");
        }
    }

    @Test
    void keysAreSentAfterEventTypes() {
        server.on("POST", EVENT_TYPES_PATH, 200, EVENT_TYPES_OK);
        server.on("POST", KEYS_PATH, 200, KEYS_OK);
        client().definitions().sync(DefinitionSet.define("acme")
                .withSearchableKeys(List.of("order"))
                .withEventTypes(List.of(
                        Definitions.EventType.of("acme:sales:order:created", "Created"))));
        List<String> paths = syncCalls().stream()
                .map(r -> r.pathAndQuery().split("\\?")[0]).toList();
        assertEquals(List.of(EVENT_TYPES_PATH, KEYS_PATH), paths);
    }

    @Test
    void resourceMethodSyncsKeysOnce() throws Exception {
        server.on("POST", KEYS_PATH, 200, KEYS_OK);
        var response = client().searchableKeys().sync("acme", List.of("order", "order"), true);
        assertEquals(2, response.getCreated());
        JsonNode body = MAPPER.readTree(syncCalls().get(0).body());
        assertEquals(1, body.get("keys").size());
    }
}
