package io.flowcatalyst.sdk.resources;

import io.flowcatalyst.sdk.generated.model.ConnectionListResponse;
import io.flowcatalyst.sdk.generated.model.ConnectionResponse;
import io.flowcatalyst.sdk.generated.model.CreateConnectionRequest;
import io.flowcatalyst.sdk.generated.model.UpdateConnectionRequest;
import io.flowcatalyst.sdk.http.Transport;
import java.util.LinkedHashMap;
import java.util.Map;

/** Connections resource — manage delivery connections (HTTP targets, queues). */
public final class ConnectionsResource {

    private final Transport transport;

    public ConnectionsResource(Transport transport) {
        this.transport = transport;
    }

    /** List connections, optionally filtered by status and/or client. */
    public ConnectionListResponse list(String status, String clientId) {
        Map<String, Object> query = new LinkedHashMap<>();
        query.put("status", status);
        query.put("clientId", clientId);
        return transport.get("/api/connections", query, ConnectionListResponse.class);
    }

    public ConnectionResponse get(String id) {
        return transport.get("/api/connections/" + Transport.enc(id), null, ConnectionResponse.class);
    }

    public ConnectionResponse create(CreateConnectionRequest data) {
        return transport.post("/api/connections", data, ConnectionResponse.class);
    }

    public void update(String id, UpdateConnectionRequest data) {
        transport.put("/api/connections/" + Transport.enc(id), data, Void.class);
    }

    public void delete(String id) {
        transport.delete("/api/connections/" + Transport.enc(id), Void.class);
    }

    /**
     * Pause (hold) a connection: jobs for its subscriptions are still created and wait, pending,
     * until {@link #activate}. Returns the updated connection.
     */
    public ConnectionResponse pause(String id) {
        return transport.post(
                "/api/connections/" + Transport.enc(id) + "/pause", null, ConnectionResponse.class);
    }

    /**
     * Activate a paused connection: PAUSED to ACTIVE, releasing its held jobs. The platform refuses
     * a DISABLED connection with 409 {@code CONNECTION_DISABLED} (use {@link #enable}). Returns the
     * updated connection.
     */
    public ConnectionResponse activate(String id) {
        return transport.post(
                "/api/connections/" + Transport.enc(id) + "/activate", null, ConnectionResponse.class);
    }

    /**
     * Disable (turn off) a connection: its subscriptions create no jobs until {@link #enable}, and a
     * new dispatch job naming it is refused with 409 {@code CONNECTION_DISABLED}; jobs already
     * pending stay held. Returns the updated connection.
     */
    public ConnectionResponse disable(String id) {
        return transport.post(
                "/api/connections/" + Transport.enc(id) + "/disable", null, ConnectionResponse.class);
    }

    /**
     * Enable a disabled connection: DISABLED to ACTIVE. The platform refuses a PAUSED connection
     * with 409 {@code CONNECTION_PAUSED} (use {@link #activate}). Returns the updated connection.
     */
    public ConnectionResponse enable(String id) {
        return transport.post(
                "/api/connections/" + Transport.enc(id) + "/enable", null, ConnectionResponse.class);
    }
}
