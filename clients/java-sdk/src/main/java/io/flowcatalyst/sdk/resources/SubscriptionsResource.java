package io.flowcatalyst.sdk.resources;

import io.flowcatalyst.sdk.generated.model.CreateSubscriptionRequest;
import io.flowcatalyst.sdk.generated.model.CreatedResponse;
import io.flowcatalyst.sdk.generated.model.SubscriptionListResponse;
import io.flowcatalyst.sdk.generated.model.SubscriptionResponse;
import io.flowcatalyst.sdk.generated.model.SyncResultResponse;
import io.flowcatalyst.sdk.generated.model.SyncSubscriptionInputRequest;
import io.flowcatalyst.sdk.generated.model.SyncSubscriptionsRequest;
import io.flowcatalyst.sdk.generated.model.UpdateSubscriptionRequest;
import io.flowcatalyst.sdk.http.Transport;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/** Subscriptions resource — manage event subscriptions. */
public final class SubscriptionsResource {

    private final Transport transport;

    public SubscriptionsResource(Transport transport) {
        this.transport = transport;
    }

    /** List subscriptions, optionally filtered by status and/or client. */
    public SubscriptionListResponse list(String status, String clientId) {
        Map<String, Object> query = new LinkedHashMap<>();
        query.put("status", status);
        query.put("clientId", clientId);
        return transport.get("/api/subscriptions", query, SubscriptionListResponse.class);
    }

    public SubscriptionResponse get(String id) {
        return transport.get(
                "/api/subscriptions/" + Transport.enc(id), null, SubscriptionResponse.class);
    }

    public CreatedResponse create(CreateSubscriptionRequest data) {
        return transport.post("/api/subscriptions", data, CreatedResponse.class);
    }

    public void update(String id, UpdateSubscriptionRequest data) {
        transport.put("/api/subscriptions/" + Transport.enc(id), data, Void.class);
    }

    public void delete(String id) {
        transport.delete("/api/subscriptions/" + Transport.enc(id), Void.class);
    }

    /**
     * Pause (hold) a subscription: dispatch jobs are still created for its events and wait, pending,
     * until {@link #resume}. To stop creating jobs at all, use {@link #disable}.
     */
    public void pause(String id) {
        transport.post("/api/subscriptions/" + Transport.enc(id) + "/pause", null, Void.class);
    }

    /**
     * Resume a paused (held) subscription: PAUSED to ACTIVE, releasing its held jobs. The platform
     * refuses a DISABLED subscription with 409 {@code SUBSCRIPTION_DISABLED} (use {@link #enable}).
     */
    public void resume(String id) {
        transport.post("/api/subscriptions/" + Transport.enc(id) + "/resume", null, Void.class);
    }

    /**
     * Disable (turn off) a subscription: no dispatch jobs are created until {@link #enable}. Events
     * stay available for replay after enabling.
     */
    public void disable(String id) {
        transport.post("/api/subscriptions/" + Transport.enc(id) + "/disable", null, Void.class);
    }

    /**
     * Enable a disabled subscription: DISABLED to ACTIVE. The platform refuses a PAUSED subscription
     * with 409 {@code SUBSCRIPTION_PAUSED} (use {@link #resume}).
     */
    public void enable(String id) {
        transport.post("/api/subscriptions/" + Transport.enc(id) + "/enable", null, Void.class);
    }

    /**
     * Sync subscriptions for an application.
     * Calls {@code POST /api/applications/{appCode}/subscriptions/sync}.
     */
    public SyncResultResponse sync(
            String applicationCode,
            List<SyncSubscriptionInputRequest> subscriptions,
            boolean removeUnlisted) {
        SyncSubscriptionsRequest body = new SyncSubscriptionsRequest().subscriptions(subscriptions);
        // Repeatable (retried on 502/503/504): the platform's SDK sync routes are one
        // declarative, idempotent batch (internal/platform/sdksync/api.go), so a repeat
        // leaves the same state; its answer then describes the second pass.
        return transport.postRepeatable(
                "/api/applications/" + Transport.enc(applicationCode) + "/subscriptions/sync",
                Map.of("removeUnlisted", removeUnlisted),
                body,
                SyncResultResponse.class);
    }
}
