<?php

declare(strict_types=1);

namespace FlowCatalyst\Client\Resources;

use FlowCatalyst\Client\FlowCatalystClient;
use FlowCatalyst\DTOs\Responses\SearchableKeysSyncResult;

class SearchableKeys
{
    public function __construct(
        private readonly FlowCatalystClient $client
    ) {}

    /**
     * Sync an application's searchable keys: the event / dispatch-job tag
     * keys the platform indexes. With `$removeUnlisted` the keys a sync
     * created that are not in the list are removed; keys declared in the
     * console never are.
     *
     * @param string[] $keys
     */
    public function sync(
        string $applicationCode,
        array $keys,
        bool $removeUnlisted = false,
    ): SearchableKeysSyncResult {
        $query = $removeUnlisted ? '?removeUnlisted=true' : '';

        $response = $this->client->request(
            'POST',
            "/api/applications/{$applicationCode}/searchable-keys/sync{$query}",
            ['json' => ['keys' => array_values(array_unique(array_map('strval', $keys)))]],
            // Declarative sync, one idempotent batch on the platform: safe to send again.
            repeatable: true,
        );

        return SearchableKeysSyncResult::fromArray($response);
    }
}
