package io.flowcatalyst.sdk.resources;

import io.flowcatalyst.sdk.generated.model.SyncSearchableKeysRequest;
import io.flowcatalyst.sdk.generated.model.SyncSearchableKeysResponse;
import io.flowcatalyst.sdk.http.Transport;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;

/**
 * Searchable keys resource: the key names of the key/value tags on events and dispatch jobs that
 * the platform indexes for an application.
 */
public final class SearchableKeysResource {

    private final Transport transport;

    public SearchableKeysResource(Transport transport) {
        this.transport = transport;
    }

    /**
     * Sync searchable keys for an application; a key listed twice is sent once.
     * Calls {@code POST /api/applications/{appCode}/searchable-keys/sync}.
     */
    public SyncSearchableKeysResponse sync(
            String applicationCode, List<String> keys, boolean removeUnlisted) {
        SyncSearchableKeysRequest body =
                new SyncSearchableKeysRequest().keys(List.copyOf(new LinkedHashSet<>(keys)));
        // Repeatable (retried on 502/503/504): a declarative, idempotent batch like the other
        // SDK sync routes.
        return transport.postRepeatable(
                "/api/applications/" + Transport.enc(applicationCode) + "/searchable-keys/sync",
                Map.of("removeUnlisted", removeUnlisted),
                body,
                SyncSearchableKeysResponse.class);
    }
}
