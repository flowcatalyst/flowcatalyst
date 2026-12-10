<?php

declare(strict_types=1);

namespace FlowCatalyst\Tests\Unit\Outbox;

use FlowCatalyst\Outbox\DTOs\CreateAuditLogDto;
use FlowCatalyst\Outbox\DTOs\CreateEventDto;
use FlowCatalyst\Outbox\DTOs\CreatePushDto;
use PHPUnit\Framework\TestCase;

final class CreateEventDtoTest extends TestCase
{
    public function test_array_data_is_json_encoded(): void
    {
        $payload = CreateEventDto::create('shop:orders:order:placed', ['id' => 7, 'total' => 1.5])->toPayload('row1');
        $this->assertSame('{"id":7,"total":1.5}', $payload['data']);
    }

    /** A string is the JSON itself: no decode and re-encode, so its bytes are kept. */
    public function test_string_data_passes_through_unchanged(): void
    {
        $json = '{"z":1,  "a":"café\/x","n":1.0}';
        $payload = CreateEventDto::create('shop:orders:order:placed', $json)
            ->withSubject('order/1') // a later wither keeps the string
            ->toPayload('row1');
        $this->assertSame($json, $payload['data']);
        $this->assertSame('order/1', $payload['subject']);
    }

    public function test_string_data_that_is_not_json_is_refused(): void
    {
        $this->expectException(\InvalidArgumentException::class);
        CreateEventDto::create('shop:orders:order:placed', '{"unterminated":');
    }

    public function test_an_empty_string_is_refused(): void
    {
        $this->expectException(\InvalidArgumentException::class);
        new CreateEventDto('shop:orders:order:placed', '');
    }

    public function test_time_is_sent_as_utc_rfc3339_with_milliseconds_when_set(): void
    {
        $base = CreateEventDto::create('shop:orders:order:placed', ['a' => 1]);
        $this->assertArrayNotHasKey('time', $base->toPayload('row1'), 'unset time is left to the platform');

        $payload = $base
            ->withTime(new \DateTimeImmutable('2026-12-01 12:15:02.481', new \DateTimeZone('Africa/Johannesburg')))
            ->withCorrelationId('c1') // a later wither keeps time
            ->toPayload('row1');
        $this->assertSame('2026-12-01T10:15:02.481Z', $payload['time']);
        $this->assertSame('c1', $payload['correlationId']);

        $this->assertSame(
            '2026-12-01T10:15:02.000Z',
            $base->withTime(new \DateTime('2026-12-01T10:15:02Z'))->toPayload()['time'],
        );
    }

    /** The withers were collapsed onto one copy helper; every field must survive a chain. */
    public function test_every_field_survives_a_chain_of_withers(): void
    {
        $dto = CreateEventDto::create('shop:orders:order:placed', '{"a":1}')
            ->withTime(new \DateTimeImmutable('2026-01-01T00:00:00Z'))
            ->withHeaders(['h' => '1'])
            ->withSource('svc')
            ->withSubject('s')
            ->withCorrelationId('corr')
            ->withCausationId('cause')
            ->withDeduplicationId('dedup')
            ->withMessageGroup('grp')
            ->withClientCode('acme')
            ->withContextData([['key' => 'k', 'value' => 'v']]);
        $payload = $dto->toPayload('row1');

        $this->assertSame(['h' => '1'], $dto->headers);
        $this->assertSame([
            'specVersion' => '1.0',
            'type' => 'shop:orders:order:placed',
            'source' => 'svc',
            'subject' => 's',
            'time' => '2026-01-01T00:00:00.000Z',
            'data' => '{"a":1}',
            'correlationId' => 'corr',
            'causationId' => 'cause',
            'deduplicationId' => 'dedup',
            'messageGroup' => 'grp',
            'clientCode' => 'acme',
            'contextData' => [['key' => 'k', 'value' => 'v']],
        ], $payload);
    }

    /** Write-path contract section 7: `_platform` is no client's identifier, so it is left out. */
    public function test_the_platforms_own_client_code_is_left_out(): void
    {
        $event = CreateEventDto::create('shop:orders:order:placed', []);
        $this->assertArrayNotHasKey('clientCode', $event->withClientCode(CreatePushDto::PLATFORM_CLIENT_CODE)->toPayload('row1'));
        $this->assertSame('acme', $event->withClientCode('acme')->toPayload('row1')['clientCode']);
        $audit = CreateAuditLogDto::create('Order', 'o1', 'place');
        $this->assertArrayNotHasKey('clientCode', $audit->withClientCode(CreatePushDto::PLATFORM_CLIENT_CODE)->toPayload());
        $this->assertSame('acme', $audit->withClientCode('acme')->toPayload()['clientCode']);
    }
}
