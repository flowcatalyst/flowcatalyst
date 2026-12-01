<?php

declare(strict_types=1);

namespace FlowCatalyst\Tests\Unit\Outbox;

use FlowCatalyst\Exceptions\OutboxException;
use FlowCatalyst\FlowCatalystServiceProvider;
use FlowCatalyst\Outbox\Contracts\OutboxDriver;
use FlowCatalyst\Outbox\Drivers\DatabaseDriver;
use FlowCatalyst\Outbox\OutboxManager;
use Illuminate\Support\Facades\DB;
use Illuminate\Support\Facades\Log;
use Illuminate\Support\Facades\Schema;
use Orchestra\Testbench\TestCase;

/**
 * A database-driver write outside a transaction warns by default; the warning
 * can be turned off (`flowcatalyst.outbox.warn_outside_transaction`), and
 * strict mode still refuses the write whatever that says.
 */
final class OutsideTransactionWarningTest extends TestCase
{
    /** Set per test before the app boots. */
    private ?bool $warnConfig = null;

    protected function getPackageProviders($app): array
    {
        return [FlowCatalystServiceProvider::class];
    }

    protected function defineEnvironment($app): void
    {
        $app['config']->set('database.default', 'testing');
        $app['config']->set('database.connections.testing', [
            'driver' => 'sqlite',
            'database' => ':memory:',
            'prefix' => '',
        ]);
        $app['config']->set('flowcatalyst.outbox.client_id', 'cli_1');
        if ($this->warnConfig !== null) {
            $app['config']->set('flowcatalyst.outbox.warn_outside_transaction', $this->warnConfig);
        }
    }

    private function createTable(): void
    {
        Schema::create('outbox_messages', function ($table) {
            $table->string('id')->primary();
            $table->string('type');
            $table->string('message_group')->nullable();
            $table->text('payload');
            $table->smallInteger('status');
            $table->string('created_at');
            $table->string('updated_at');
            $table->string('client_id');
            $table->integer('payload_size');
            $table->text('headers')->nullable();
        });
    }

    private static function row(): array
    {
        return [
            'id' => 'r' . bin2hex(random_bytes(4)),
            'type' => 'EVENT',
            'message_group' => null,
            'payload' => '{}',
            'status' => 0,
            'created_at' => '2026-12-01 10:00:00.000',
            'updated_at' => '2026-12-01 10:00:00.000',
            'client_id' => 'cli_1',
            'payload_size' => 2,
            'headers' => null,
        ];
    }

    public function test_the_default_warns_outside_a_transaction(): void
    {
        $this->createTable();
        Log::shouldReceive('warning')->once();
        (new DatabaseDriver(null))->insert(self::row());
        $this->assertSame(1, DB::table('outbox_messages')->count());
    }

    public function test_the_warning_can_be_turned_off(): void
    {
        $this->createTable();
        Log::shouldReceive('warning')->never();
        $driver = new DatabaseDriver(null, warnOutsideTransaction: false);
        $driver->insert(self::row());
        $driver->insertBatch([self::row(), self::row()]);
        $this->assertSame(3, DB::table('outbox_messages')->count());
    }

    public function test_inside_a_transaction_there_is_no_warning(): void
    {
        $this->createTable();
        Log::shouldReceive('warning')->never();
        DB::transaction(fn() => (new DatabaseDriver(null))->insert(self::row()));
        $this->assertSame(1, DB::table('outbox_messages')->count());
    }

    public function test_strict_mode_still_refuses_with_the_warning_off(): void
    {
        $this->createTable();
        Log::shouldReceive('warning')->never();
        $this->expectException(OutboxException::class);
        (new DatabaseDriver(null, strictTransactions: true, warnOutsideTransaction: false))->insert(self::row());
    }

    public function test_the_service_provider_wires_the_config_off(): void
    {
        $this->warnConfig = false;
        $this->refreshApplication();
        $this->createTable();
        Log::shouldReceive('warning')->never();

        $this->app->make(OutboxDriver::class)->insert(self::row());
        OutboxManager::driverForConnection(null)->insert(self::row());
        $this->assertSame(2, DB::table('outbox_messages')->count());
    }

    public function test_the_service_provider_warns_by_default(): void
    {
        $this->createTable();
        Log::shouldReceive('warning')->twice();

        $this->app->make(OutboxDriver::class)->insert(self::row());
        OutboxManager::driverForConnection(null)->insert(self::row());
    }

    public function test_an_explicit_argument_to_driver_for_connection_wins_over_the_config(): void
    {
        $this->warnConfig = true;
        $this->refreshApplication();
        $this->createTable();
        Log::shouldReceive('warning')->never();

        OutboxManager::driverForConnection(null, warnOutsideTransaction: false)->insert(self::row());
        $this->assertSame(1, DB::table('outbox_messages')->count());
    }
}
