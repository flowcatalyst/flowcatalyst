<?php

declare(strict_types=1);

namespace FlowCatalyst\Client\Resources;

use FlowCatalyst\Client\FlowCatalystClient;
use FlowCatalyst\DTOs\Connection;
use FlowCatalyst\DTOs\Requests\CreateConnectionRequest;
use FlowCatalyst\DTOs\Requests\SyncConnectionEntry;
use FlowCatalyst\DTOs\Requests\UpdateConnectionRequest;
use FlowCatalyst\DTOs\Responses\ConnectionList;
use FlowCatalyst\DTOs\Responses\SyncResult;

class Connections
{
    public function __construct(
        private readonly FlowCatalystClient $client
    ) {}

    /**
     * List connections with optional filters.
     */
    public function list(
        ?string $clientId = null,
        ?string $status = null,
        ?string $serviceAccountId = null,
    ): ConnectionList {
        $queryParams = [];
        if ($clientId !== null) {
            $queryParams['clientId'] = $clientId;
        }
        if ($status !== null) {
            $queryParams['status'] = $status;
        }
        if ($serviceAccountId !== null) {
            $queryParams['serviceAccountId'] = $serviceAccountId;
        }
        $query = !empty($queryParams) ? '?' . http_build_query($queryParams) : '';
        $response = $this->client->request('GET', "/api/connections{$query}");

        return ConnectionList::fromArray($response);
    }

    /**
     * Get a connection by ID.
     */
    public function get(string $id): Connection
    {
        $response = $this->client->request('GET', "/api/connections/{$id}");

        return Connection::fromArray($response);
    }

    /**
     * Create a new connection.
     *
     * Returns the created connection's ID. Call `get($id)` if you need
     * the full record.
     */
    public function create(CreateConnectionRequest $request): string
    {
        $response = $this->client->request('POST', '/api/connections', [
            'json' => $request->toArray(),
        ]);

        return (string) $response['id'];
    }

    /**
     * Update a connection.
     */
    public function update(string $id, UpdateConnectionRequest $request): Connection
    {
        $response = $this->client->request('PUT', "/api/connections/{$id}", [
            'json' => $request->toArray(),
        ]);

        return Connection::fromArray($response);
    }

    /**
     * Delete a connection.
     */
    public function delete(string $id): void
    {
        $this->client->request('DELETE', "/api/connections/{$id}");
    }

    /**
     * Pause (hold) a connection: jobs for its subscriptions are still created
     * and wait, pending, until activate().
     */
    public function pause(string $id): Connection
    {
        $response = $this->client->request('POST', "/api/connections/{$id}/pause");

        return Connection::fromArray($response);
    }

    /**
     * Activate a paused connection: PAUSED -> ACTIVE, releasing its held
     * jobs. The platform refuses a DISABLED connection with 409
     * CONNECTION_DISABLED (use enable()).
     */
    public function activate(string $id): Connection
    {
        $response = $this->client->request('POST', "/api/connections/{$id}/activate");

        return Connection::fromArray($response);
    }

    /**
     * Disable (turn off) a connection: its subscriptions create no jobs until
     * enable(), and a new dispatch job naming it is refused with 409
     * CONNECTION_DISABLED. Jobs already pending stay held.
     */
    public function disable(string $id): Connection
    {
        $response = $this->client->request('POST', "/api/connections/{$id}/disable");

        return Connection::fromArray($response);
    }

    /**
     * Enable a disabled connection: DISABLED -> ACTIVE. The platform refuses
     * a PAUSED connection with 409 CONNECTION_PAUSED (use activate()).
     */
    public function enable(string $id): Connection
    {
        $response = $this->client->request('POST', "/api/connections/{$id}/enable");

        return Connection::fromArray($response);
    }

    /**
     * Sync connections for an application. Creates/updates connections with
     * source=`API` and, when `$removeUnlisted` is true, removes API/CODE
     * -sourced connections not in the sync list. The platform assigns each
     * new connection's service account itself (the application's
     * provisioned one) — never the caller's.
     *
     * @param SyncConnectionEntry[] $connections
     * @param string|null $clientId The client (id or identifier slug) these
     *        connections are scoped to. Null = global (client-less).
     */
    public function sync(
        string $applicationCode,
        array $connections,
        ?string $clientId = null,
        bool $removeUnlisted = false,
    ): SyncResult {
        $query = $removeUnlisted ? '?removeUnlisted=true' : '';

        $body = [
            'connections' => array_map(
                fn(SyncConnectionEntry $entry) => $entry->toArray(),
                $connections,
            ),
        ];
        if ($clientId !== null) {
            $body['clientId'] = $clientId;
        }

        $response = $this->client->request(
            'POST',
            "/api/applications/{$applicationCode}/connections/sync{$query}",
            ['json' => $body],
            // Declarative sync, one idempotent batch on the platform (sdksync): safe to send again.
            repeatable: true,
        );

        return SyncResult::fromArray($response);
    }
}
