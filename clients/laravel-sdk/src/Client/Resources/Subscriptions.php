<?php

declare(strict_types=1);

namespace FlowCatalyst\Client\Resources;

use FlowCatalyst\Client\FlowCatalystClient;
use FlowCatalyst\DTOs\Requests\CreateSubscriptionRequest;
use FlowCatalyst\DTOs\Requests\SyncSubscriptionEntry;
use FlowCatalyst\DTOs\Requests\UpdateSubscriptionRequest;
use FlowCatalyst\DTOs\Responses\SubscriptionList;
use FlowCatalyst\DTOs\Responses\SyncResult;
use FlowCatalyst\DTOs\Subscription;

class Subscriptions
{
    public function __construct(
        private readonly FlowCatalystClient $client
    ) {}

    /**
     * List subscriptions.
     */
    public function list(
        ?string $clientId = null,
        ?string $status = null,
    ): SubscriptionList {
        $queryParams = [];
        if ($clientId !== null) {
            $queryParams['clientId'] = $clientId;
        }
        if ($status !== null) {
            $queryParams['status'] = $status;
        }
        $query = !empty($queryParams) ? '?' . http_build_query($queryParams) : '';
        $response = $this->client->request('GET', "/api/subscriptions{$query}");

        return SubscriptionList::fromArray($response);
    }

    /**
     * Get a subscription by ID.
     */
    public function get(string $id): Subscription
    {
        $response = $this->client->request('GET', "/api/subscriptions/{$id}");

        return Subscription::fromArray($response);
    }

    /**
     * Create a new subscription.
     *
     * Returns the created subscription's ID. Call `get($id)` if you need
     * the full record.
     */
    public function create(CreateSubscriptionRequest $request): string
    {
        $response = $this->client->request('POST', '/api/subscriptions', [
            'json' => $request->toArray(),
        ]);

        return (string) $response['id'];
    }

    /**
     * Update a subscription. The platform responds with 204 No Content.
     */
    public function update(string $id, UpdateSubscriptionRequest $request): void
    {
        $this->client->request('PUT', "/api/subscriptions/{$id}", [
            'json' => $request->toArray(),
        ]);
    }

    /**
     * Delete a subscription.
     */
    public function delete(string $id): void
    {
        $this->client->request('DELETE', "/api/subscriptions/{$id}");
    }

    /**
     * Pause (hold) a subscription: dispatch jobs are still created for its
     * events and wait, pending, until resume(). To stop creating jobs at all,
     * use disable().
     */
    public function pause(string $id): Subscription
    {
        $response = $this->client->request('POST', "/api/subscriptions/{$id}/pause");

        return Subscription::fromArray($response);
    }

    /**
     * Resume a paused (held) subscription: PAUSED -> ACTIVE, releasing its
     * held jobs. The platform refuses a DISABLED subscription with 409
     * SUBSCRIPTION_DISABLED (use enable()).
     */
    public function resume(string $id): Subscription
    {
        $response = $this->client->request('POST', "/api/subscriptions/{$id}/resume");

        return Subscription::fromArray($response);
    }

    /**
     * Disable (turn off) a subscription: no dispatch jobs are created until
     * enable(). Events stay available for replay after enabling. The
     * platform responds with 204 No Content.
     */
    public function disable(string $id): void
    {
        $this->client->request('POST', "/api/subscriptions/{$id}/disable");
    }

    /**
     * Enable a disabled subscription: DISABLED -> ACTIVE. The platform
     * refuses a PAUSED subscription with 409 SUBSCRIPTION_PAUSED (use
     * resume()). The platform responds with 204 No Content.
     */
    public function enable(string $id): void
    {
        $this->client->request('POST', "/api/subscriptions/{$id}/enable");
    }

    /**
     * Sync subscriptions for an application. Creates/updates subscriptions
     * with source=`API` and, when `$removeUnlisted` is true, removes
     * API-sourced subscriptions not in the sync list.
     *
     * @param SyncSubscriptionEntry[] $subscriptions
     * @param string|null $clientId The client (id or identifier slug) these
     *        subscriptions are scoped to. Null = global (client-less).
     */
    public function sync(
        string $applicationCode,
        array $subscriptions,
        bool $removeUnlisted = false,
        ?string $clientId = null,
    ): SyncResult {
        $query = $removeUnlisted ? '?removeUnlisted=true' : '';

        $body = [
            'subscriptions' => array_map(
                fn(SyncSubscriptionEntry $entry) => $entry->toArray(),
                $subscriptions,
            ),
        ];
        if ($clientId !== null) {
            $body['clientId'] = $clientId;
        }

        $response = $this->client->request(
            'POST',
            "/api/applications/{$applicationCode}/subscriptions/sync{$query}",
            ['json' => $body],
            // Declarative sync, one idempotent batch on the platform (sdksync): safe to send again.
            repeatable: true,
        );

        return SyncResult::fromArray($response);
    }
}
