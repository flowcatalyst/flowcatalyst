<?php

declare(strict_types=1);

namespace FlowCatalyst\Tests\Unit\Sync;

use FlowCatalyst\Client\FlowCatalystClient;
use FlowCatalyst\Client\Resources\EventTypes;
use FlowCatalyst\Client\Resources\SearchableKeys;
use FlowCatalyst\Exceptions\FlowCatalystException;
use FlowCatalyst\Sync\DefinitionSynchronizer;
use FlowCatalyst\Sync\EventTypeDefinition;
use FlowCatalyst\Sync\SyncDefinitionSet;
use FlowCatalyst\Sync\SyncOptions;
use PHPUnit\Framework\Attributes\DataProvider;
use PHPUnit\Framework\TestCase;

/**
 * An application's searchable keys ride the definition sync as a category
 * beside event types: `POST /api/applications/{appCode}/searchable-keys/sync`
 * with {keys: [...]}, `removeUnlisted` as a query flag.
 */
final class SearchableKeysSyncTest extends TestCase
{
    private const KEYS_RESPONSE = [
        'applicationCode' => 'acme',
        'created' => 1,
        'updated' => 0,
        'deleted' => 2,
        'unchanged' => 1,
        'syncedCodes' => ['order', 'shipment'],
    ];

    private const EVENT_TYPES_RESPONSE = [
        'applicationCode' => 'acme',
        'created' => 1,
        'updated' => 0,
        'deleted' => 0,
        'syncedCodes' => ['acme:orders:order:placed'],
    ];

    /**
     * @param list<array{0: string, 1: string, 2: array}> $calls
     * @param array<string, \Throwable> $failures keyed by path fragment
     */
    private function synchronizer(array &$calls, array $failures = []): DefinitionSynchronizer
    {
        $client = $this->createStub(FlowCatalystClient::class);
        $client->method('request')->willReturnCallback(function (string $method, string $path, array $options = []) use (&$calls, $failures) {
            $calls[] = [$method, $path, $options];
            foreach ($failures as $fragment => $failure) {
                if (str_contains($path, $fragment)) {
                    throw $failure;
                }
            }
            return str_contains($path, '/searchable-keys/') ? self::KEYS_RESPONSE : self::EVENT_TYPES_RESPONSE;
        });
        // The real resources over the faked transport, so the request is what goes on the wire.
        $client->method('eventTypes')->willReturn(new EventTypes($client));
        $client->method('searchableKeys')->willReturn(new SearchableKeys($client));
        return new DefinitionSynchronizer($client);
    }

    private function eventType(): EventTypeDefinition
    {
        return new EventTypeDefinition('Order Placed', 'acme', 'orders', 'order', 'placed');
    }

    public function test_two_keys_send_one_post_with_exactly_those_keys_and_report_the_platforms_counts(): void
    {
        $calls = [];
        $set = SyncDefinitionSet::forApplication('acme')->withSearchableKeys(['order', 'shipment']);
        $result = $this->synchronizer($calls)->sync($set, SyncOptions::withRemoveUnlisted());

        $this->assertCount(1, $calls);
        [$method, $path, $options] = $calls[0];
        $this->assertSame('POST', $method);
        $this->assertSame('/api/applications/acme/searchable-keys/sync?removeUnlisted=true', $path);
        $this->assertSame(['keys' => ['order', 'shipment']], $options['json']);

        $this->assertSame(1, $result->searchableKeys['created']);
        $this->assertSame(0, $result->searchableKeys['updated']);
        $this->assertSame(2, $result->searchableKeys['deleted']);
        $this->assertSame(1, $result->searchableKeys['unchanged']);
        $this->assertTrue($result->hasSearchableKeyChanges());
        $this->assertTrue($result->hasChanges());
        $this->assertFalse($result->hasErrors());
        $this->assertSame(3, $result->getTotals()['created'] + $result->getTotals()['deleted']);
    }

    public function test_remove_unlisted_off_sends_no_query_flag(): void
    {
        $calls = [];
        $this->synchronizer($calls)->sync(SyncDefinitionSet::forApplication('acme')->withSearchableKeys(['order']));

        $this->assertSame('/api/applications/acme/searchable-keys/sync', $calls[0][1]);
    }

    public function test_no_keys_or_the_category_off_makes_no_request(): void
    {
        $calls = [];
        $this->synchronizer($calls)->sync(SyncDefinitionSet::forApplication('acme'));
        $this->assertSame([], $calls, 'no keys declared');

        $this->synchronizer($calls)->sync(SyncDefinitionSet::forApplication('acme')->withSearchableKeys([]));
        $this->assertSame([], $calls, 'empty list');

        $set = SyncDefinitionSet::forApplication('acme')->withSearchableKeys(['order']);
        $this->synchronizer($calls)->sync($set, new SyncOptions(syncSearchableKeys: false));
        $this->assertSame([], $calls, 'category off');

        foreach ([SyncOptions::rolesOnly(), SyncOptions::eventTypesOnly(), SyncOptions::subscriptionsOnly(), SyncOptions::connectionsOnly(),
            SyncOptions::dispatchPoolsOnly(), SyncOptions::principalsOnly(), SyncOptions::processesOnly(), SyncOptions::scheduledJobsOnly(),
            SyncOptions::openapiOnly(), SyncOptions::pushOnly()] as $options) {
            $this->assertFalse($options->syncSearchableKeys);
        }
        $this->assertTrue(SyncOptions::defaults()->syncSearchableKeys);
        $this->assertTrue(SyncOptions::withRemoveUnlisted()->withRemoveUnlistedEnabled()->syncSearchableKeys);

        $this->synchronizer($calls)->sync($set, SyncOptions::searchableKeysOnly());
        $this->assertCount(1, $calls);
    }

    public function test_duplicated_keys_are_sent_once(): void
    {
        $calls = [];
        $set = SyncDefinitionSet::forApplication('acme')
            ->withSearchableKeys(['order', 'shipment', 'order'])
            ->addSearchableKey('shipment');
        $this->assertSame(['order', 'shipment'], $set->getSearchableKeys());

        $this->synchronizer($calls)->sync($set);

        $this->assertSame(['keys' => ['order', 'shipment']], $calls[0][2]['json']);
    }

    /**
     * @return array<string, array{0: int}>
     */
    public static function failingStatuses(): array
    {
        return ['400' => [400], '500' => [500]];
    }

    #[DataProvider('failingStatuses')]
    public function test_a_failing_response_lands_in_the_results_error_like_an_event_types_failure(int $status): void
    {
        $failure = new FlowCatalystException('keys refused', $status);

        $calls = [];
        $keysResult = $this->synchronizer($calls, ['/searchable-keys/' => $failure])
            ->sync(SyncDefinitionSet::forApplication('acme')->withSearchableKeys(['order']));

        $calls = [];
        $eventTypesResult = $this->synchronizer($calls, ['/event-types/' => new FlowCatalystException('keys refused', $status)])
            ->sync(SyncDefinitionSet::forApplication('acme')->withEventTypes([$this->eventType()]));

        $this->assertTrue($keysResult->hasErrors());
        $this->assertSame(['searchableKeys' => 'keys refused'], $keysResult->getErrors());
        $this->assertSame(0, $keysResult->searchableKeys['created']);
        // the same overall outcome as an event-types failure
        $this->assertSame($eventTypesResult->hasErrors(), $keysResult->hasErrors());
        $this->assertSame($eventTypesResult->hasChanges(), $keysResult->hasChanges());
        $this->assertSame(['eventTypes' => 'keys refused'], $eventTypesResult->getErrors());
    }

    public function test_a_failed_event_types_step_does_not_stop_the_keys_step(): void
    {
        $calls = [];
        $set = SyncDefinitionSet::forApplication('acme')->withEventTypes([$this->eventType()])->withSearchableKeys(['order']);
        $result = $this->synchronizer($calls, ['/event-types/' => new FlowCatalystException('boom', 500)])->sync($set);

        $this->assertCount(2, $calls);
        $this->assertSame(['eventTypes' => 'boom'], $result->getErrors());
        $this->assertSame(1, $result->searchableKeys['created']);
    }

    public function test_keys_run_after_event_types(): void
    {
        $calls = [];
        $set = SyncDefinitionSet::forApplication('acme')
            ->withSearchableKeys(['order'])
            ->withEventTypes([$this->eventType()]);
        $this->synchronizer($calls)->sync($set);

        $this->assertSame(
            ['/api/applications/acme/event-types/sync', '/api/applications/acme/searchable-keys/sync'],
            array_column($calls, 1),
        );
    }

    public function test_merged_sets_union_their_keys_and_a_keys_only_set_is_not_empty(): void
    {
        $a = SyncDefinitionSet::forApplication('acme')->withSearchableKeys(['order']);
        $b = SyncDefinitionSet::forApplication('acme')->forClient('beta')->withSearchableKeys(['order', 'shipment']);

        $this->assertFalse($a->isEmpty());
        $this->assertSame(['order', 'shipment'], $a->merge($b)->getSearchableKeys());

        $calls = [];
        $this->synchronizer($calls)->syncGrouped([$a, $b]);
        $this->assertCount(1, $calls);
        $this->assertSame(['keys' => ['order', 'shipment']], $calls[0][2]['json']);
    }
}
