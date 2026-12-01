<?php

declare(strict_types=1);

namespace FlowCatalyst\Tests\Unit\Outbox;

use FlowCatalyst\Outbox\DTOs\CreateDispatchJobDto;
use PHPUnit\Framework\TestCase;

final class CreateDispatchJobDtoTest extends TestCase
{
    public function test_queue_is_omitted_when_unset_but_carried_when_set(): void
    {
        $base = CreateDispatchJobDto::create(
            source: 'svc',
            code: 'app:sub:agg:act',
            targetUrl: 'https://example.com/hook',
            payload: '{"k":1}',
            dispatchPoolId: 'pool-1',
        );

        $this->assertArrayNotHasKey(
            'queue',
            $base->toPayload(),
            'an unset queue must be omitted, never defaulted',
        );

        $withQueue = $base->withQueue('HIGH_PRIORITY');
        $this->assertSame('HIGH_PRIORITY', $withQueue->toPayload()['queue']);
    }

    /**
     * Every wither hand-copies all fields into a new instance, so one that
     * forgets `queue` drops it the moment it is chained after withQueue() —
     * invisible to a test that only calls withQueue() last. Chains through a
     * later wither instead.
     */
    public function test_queue_survives_a_later_wither(): void
    {
        $job = CreateDispatchJobDto::create(
            source: 'svc',
            code: 'app:sub:agg:act',
            targetUrl: 'https://example.com/hook',
            payload: '{"k":1}',
            dispatchPoolId: 'pool-1',
        )->withQueue('HIGH_PRIORITY')->withMessageGroup('grp-1');

        $payload = $job->toPayload();
        $this->assertSame('HIGH_PRIORITY', $payload['queue'], 'a later wither must not drop queue');
        $this->assertSame('grp-1', $payload['messageGroup']);
    }

    private function job(): CreateDispatchJobDto
    {
        return CreateDispatchJobDto::create(
            source: 'svc',
            code: 'app:sub:agg:act',
            targetUrl: 'https://example.com/hook',
            payload: '{"k":1}',
            dispatchPoolId: 'pool-1',
        );
    }

    /**
     * The platform's batch takes metadata as a list of {key, value}; an
     * object fails the whole batch. An associative array is converted
     * (key-sorted, values as strings); a list of pairs is sent as given.
     */
    public function test_metadata_is_sent_as_a_key_value_list(): void
    {
        $item = $this->job()
            ->withMetadata(['tenant' => 'acme', 'attempt' => 2, 'orderId' => 'o-1', 'flag' => true, 'none' => null])
            ->toBatchItem();

        $this->assertSame([
            ['key' => 'attempt', 'value' => '2'],
            ['key' => 'flag', 'value' => 'true'],
            ['key' => 'none', 'value' => ''],
            ['key' => 'orderId', 'value' => 'o-1'],
            ['key' => 'tenant', 'value' => 'acme'],
        ], $item['metadata']);
        $this->assertTrue(array_is_list($item['metadata']));
        $this->assertSame(
            '[{"key":"attempt","value":"2"}',
            substr((string) json_encode($item['metadata']), 0, 30),
            'encodes as a JSON array, never an object',
        );

        $pairs = [['key' => 'b', 'value' => '1'], ['key' => 'a', 'value' => '2']];
        $this->assertSame($pairs, $this->job()->withMetadata($pairs)->toBatchItem()['metadata'], 'a list is kept as given');

        $this->assertArrayNotHasKey('metadata', $this->job()->toBatchItem(), 'no metadata, no key');
    }

    public function test_client_connection_and_idempotency_key_are_sent(): void
    {
        $item = $this->job()
            ->withClientCode('acme')
            ->withClientId('clt_0000000000001')
            ->withConnectionId('con_0000000000001')
            ->withIdempotencyKey('order-1')
            ->withMessageGroup('grp') // a later wither keeps them all
            ->toBatchItem();

        $this->assertSame('acme', $item['clientCode']);
        $this->assertSame('clt_0000000000001', $item['clientId']);
        $this->assertSame('con_0000000000001', $item['connectionId']);
        $this->assertSame('order-1', $item['idempotencyKey']);
        $this->assertSame('grp', $item['messageGroup']);

        $bare = $this->job()->toBatchItem();
        foreach (['clientCode', 'clientId', 'connectionId', 'idempotencyKey'] as $absent) {
            $this->assertArrayNotHasKey($absent, $bare);
        }
    }

    /**
     * headers and retryStrategy are not honoured by the batch route, so they
     * are not sent (the withers stay for callers).
     */
    public function test_fields_the_platform_does_not_honour_are_not_sent(): void
    {
        $job = new CreateDispatchJobDto(
            source: 'svc',
            code: 'app:sub:agg:act',
            targetUrl: 'https://example.com/hook',
            payload: '{}',
            dispatchPoolId: 'pool-1',
            retryStrategy: 'fixed',
        );
        $item = $job->withHeaders(['X-A' => 'b'])->toBatchItem();

        foreach (['headers', 'retryStrategy'] as $dropped) {
            $this->assertArrayNotHasKey($dropped, $item);
        }
    }

    public function test_kind_is_sent_when_set_and_validated(): void
    {
        $this->assertArrayNotHasKey('kind', $this->job()->toBatchItem(), 'unset kind is left to the platform');
        $this->assertSame('TASK', $this->job()->withKind('TASK')->toBatchItem()['kind']);
        $this->assertSame('EVENT', $this->job()->withKind('event')->toBatchItem()['kind'], 'matched ignoring case');
        $this->assertSame(
            'TASK',
            $this->job()->withKind('TASK')->withMessageGroup('g')->toBatchItem()['kind'],
            'a later wither keeps kind',
        );

        $this->expectException(\InvalidArgumentException::class);
        $this->job()->withKind('JOB');
    }

    public function test_an_invalid_kind_in_the_constructor_is_refused(): void
    {
        $this->expectException(\InvalidArgumentException::class);
        new CreateDispatchJobDto('svc', 'app:sub:agg:act', 'https://example.com/hook', '{}', 'pool-1', kind: 'task');
    }

    /** RFC 3339 in UTC with milliseconds, whatever the value's own zone. */
    public function test_scheduled_for_and_expires_at_are_sent_as_utc_rfc3339_with_milliseconds(): void
    {
        $item = $this->job()
            ->withScheduledFor(new \DateTimeImmutable('2026-12-01 12:15:02.481', new \DateTimeZone('Africa/Johannesburg')))
            ->withExpiresAt(new \DateTime('2026-12-02T10:15:02Z'))
            ->withMessageGroup('g') // a later wither keeps both
            ->toBatchItem();

        $this->assertSame('2026-12-01T10:15:02.481Z', $item['scheduledFor']);
        $this->assertSame('2026-12-02T10:15:02.000Z', $item['expiresAt']);

        $bare = $this->job()->toBatchItem();
        $this->assertArrayNotHasKey('scheduledFor', $bare);
        $this->assertArrayNotHasKey('expiresAt', $bare);

        // The older un-prefixed withers are aliases, and are now sent too.
        $aliased = $this->job()
            ->scheduledFor(new \DateTimeImmutable('2030-01-01T00:00:00Z'))
            ->expiresAt(new \DateTimeImmutable('2030-01-02T00:00:00Z'))
            ->toBatchItem();
        $this->assertSame('2030-01-01T00:00:00.000Z', $aliased['scheduledFor']);
        $this->assertSame('2030-01-02T00:00:00.000Z', $aliased['expiresAt']);
    }

    public function test_either_time_alone_is_allowed(): void
    {
        $past = new \DateTimeImmutable('2000-01-01T00:00:00Z');
        $this->assertArrayHasKey('expiresAt', $this->job()->withExpiresAt($past)->toBatchItem());
        $this->assertArrayHasKey('scheduledFor', $this->job()->withScheduledFor($past)->toBatchItem());
    }

    public function test_expires_at_equal_to_scheduled_for_is_refused(): void
    {
        $at = new \DateTimeImmutable('2030-01-01T00:00:00Z');
        $this->expectException(\InvalidArgumentException::class);
        $this->job()->withScheduledFor($at)->withExpiresAt($at);
    }

    public function test_expires_at_before_scheduled_for_is_refused_in_either_order(): void
    {
        $early = new \DateTimeImmutable('2030-01-01T00:00:00Z');
        // A millisecond later, written in another zone: allowed (compared as instants).
        $later = $this->job()->withScheduledFor($early)
            ->withExpiresAt(new \DateTimeImmutable('2030-01-01 02:00:00.001', new \DateTimeZone('Africa/Johannesburg')))
            ->toBatchItem();
        $this->assertSame('2030-01-01T00:00:00.001Z', $later['expiresAt']);

        $this->expectException(\InvalidArgumentException::class);
        $this->job()->withExpiresAt($early)->withScheduledFor(new \DateTimeImmutable('2030-01-01T00:00:01Z'));
    }

    /** An explicit id wins on the platform; the SDK sends whatever is set. */
    public function test_pool_and_connection_codes_are_sent_when_set(): void
    {
        $item = $this->job()
            ->withDispatchPoolCode('default-pool')
            ->withConnectionCode('orders-hook')
            ->withMessageGroup('g')
            ->toBatchItem();
        $this->assertSame('default-pool', $item['dispatchPoolCode']);
        $this->assertSame('orders-hook', $item['connectionCode']);
        $this->assertSame('pool-1', $item['dispatchPoolId'], 'the id is still sent; the platform prefers it');

        $byCodeOnly = CreateDispatchJobDto::create('svc', 'app:sub:agg:act', 'https://example.com/hook', '{}', '')
            ->withDispatchPoolCode('default-pool')
            ->toBatchItem();
        $this->assertArrayNotHasKey('dispatchPoolId', $byCodeOnly);
        $this->assertSame('default-pool', $byCodeOnly['dispatchPoolCode']);

        $bare = $this->job()->toBatchItem();
        $this->assertArrayNotHasKey('dispatchPoolCode', $bare);
        $this->assertArrayNotHasKey('connectionCode', $bare);
    }

    /** The outbox row and the direct API call send the same item. */
    public function test_outbox_payload_is_the_batch_item(): void
    {
        $job = $this->job()->withMetadata(['a' => 'b'])->withConnectionId('con_1')->withClientCode('acme');
        $this->assertSame($job->toBatchItem(), $job->toPayload());
    }

    public function test_an_empty_dispatch_pool_id_is_omitted(): void
    {
        $job = CreateDispatchJobDto::create('svc', 'app:sub:agg:act', 'https://example.com/hook', '{}', '');
        $this->assertArrayNotHasKey('dispatchPoolId', $job->toBatchItem());
    }
}
