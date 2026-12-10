<?php

declare(strict_types=1);

namespace FlowCatalyst\Tests\Unit\Client\Resources;

use FlowCatalyst\Client\FlowCatalystClient;
use FlowCatalyst\Client\Resources\Connections;
use FlowCatalyst\Client\Resources\Subscriptions;
use FlowCatalyst\Enums\ConnectionStatus;
use FlowCatalyst\Enums\SubscriptionStatus;
use PHPUnit\Framework\TestCase;

/**
 * Subscriptions and connections each have two pairs of state routes: pause
 * (hold: jobs are created and wait) with resume/activate, and disable (off:
 * no jobs are created) with enable. Requests are captured at
 * FlowCatalystClient::request().
 */
final class StatusRoutesTest extends TestCase
{
    /** @var array<int, array{0: string, 1: string, 2: array}> */
    private array $calls = [];

    /** @param array<string, mixed> $answer */
    private function client(array $answer = []): FlowCatalystClient
    {
        $this->calls = [];
        $client = $this->createMock(FlowCatalystClient::class);
        $client->method('request')->willReturnCallback(
            function (string $method, string $endpoint, array $options = []) use ($answer) {
                $this->calls[] = [$method, $endpoint, $options];
                return $answer;
            }
        );

        return $client;
    }

    /** @return array<string, mixed> */
    private function connectionRow(string $status): array
    {
        return [
            'id' => 'con_1', 'code' => 'billing', 'name' => 'Billing', 'status' => $status,
            'serviceAccountId' => 'sa_1', 'createdAt' => '2026-12-10T00:00:00Z', 'updatedAt' => '2026-12-10T00:00:00Z',
        ];
    }

    public function test_subscription_disable_and_enable_post_their_routes(): void
    {
        $subs = new Subscriptions($this->client());

        $subs->disable('sub_1');
        $subs->enable('sub_1');

        $this->assertSame(['POST', '/api/subscriptions/sub_1/disable', []], $this->calls[0]);
        $this->assertSame(['POST', '/api/subscriptions/sub_1/enable', []], $this->calls[1]);
    }

    public function test_connection_disable_returns_the_disabled_connection(): void
    {
        $conns = new Connections($this->client($this->connectionRow('DISABLED')));

        $connection = $conns->disable('con_1');

        $this->assertSame(ConnectionStatus::DISABLED, $connection->status);
        $this->assertSame(['POST', '/api/connections/con_1/disable', []], $this->calls[0]);
    }

    public function test_connection_enable_returns_the_active_connection(): void
    {
        $conns = new Connections($this->client($this->connectionRow('ACTIVE')));

        $connection = $conns->enable('con_1');

        $this->assertSame(ConnectionStatus::ACTIVE, $connection->status);
        $this->assertSame(['POST', '/api/connections/con_1/enable', []], $this->calls[0]);
    }

    public function test_disabled_is_a_status_of_both(): void
    {
        $this->assertSame(SubscriptionStatus::DISABLED, SubscriptionStatus::from('DISABLED'));
        $this->assertSame(ConnectionStatus::DISABLED, ConnectionStatus::from('DISABLED'));
    }
}
