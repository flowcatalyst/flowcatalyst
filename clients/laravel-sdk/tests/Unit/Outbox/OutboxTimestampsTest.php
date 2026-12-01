<?php

declare(strict_types=1);

namespace FlowCatalyst\Tests\Unit\Outbox;

use FlowCatalyst\Outbox\Contracts\OutboxDriver;
use FlowCatalyst\Outbox\Drivers\DatabaseDriver;
use FlowCatalyst\Outbox\Drivers\MongoDriver;
use FlowCatalyst\Outbox\DTOs\CreateAuditLogDto;
use FlowCatalyst\Outbox\DTOs\CreateDispatchJobDto;
use FlowCatalyst\Outbox\DTOs\CreateEventDto;
use FlowCatalyst\Outbox\DTOs\CreatePushDto;
use FlowCatalyst\Outbox\OutboxManager;
use Illuminate\Database\Connection;
use Illuminate\Support\Facades\DB;
use Illuminate\Support\Facades\Schema;
use Orchestra\Testbench\TestCase;

/**
 * Outbox rows are stamped in UTC with milliseconds, whatever PHP's default
 * time zone; on Postgres the driver adds `+00:00` so a TIMESTAMPTZ column reads
 * it as UTC; MongoDB reads it as UTC with its milliseconds. The published
 * migration makes the columns millisecond precision.
 */
final class OutboxTimestampsTest extends TestCase
{
    private const UTC_MS = '/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}\.\d{3}$/D';

    private string $tz;

    protected function setUp(): void
    {
        parent::setUp();
        $this->tz = date_default_timezone_get();
        // Well away from UTC, so a local-time stamp cannot pass for UTC.
        date_default_timezone_set('Pacific/Kiritimati');
    }

    protected function tearDown(): void
    {
        date_default_timezone_set($this->tz);
        parent::tearDown();
    }

    protected function defineEnvironment($app): void
    {
        $app['config']->set('database.default', 'testing');
        $app['config']->set('database.connections.testing', [
            'driver' => 'sqlite',
            'database' => ':memory:',
            'prefix' => '',
        ]);
    }

    public function test_every_create_stamps_utc_with_milliseconds(): void
    {
        $driver = new TimestampRecordingDriver();
        $outbox = new OutboxManager($driver, 'cli_1', 'acme');
        $job = CreateDispatchJobDto::create('svc', 'app:sub:agg:act', 'https://example.com/hook', '{}', 'pool-1');
        $event = CreateEventDto::create('shop:orders:order:placed', ['a' => 1]);
        $audit = new CreateAuditLogDto(entityType: 'Order', entityId: 'o1', operation: 'CreateOrder', operationData: []);
        $push = CreatePushDto::create('shop:board', 'refresh', []);

        $before = new \DateTimeImmutable('now', new \DateTimeZone('UTC'));
        $outbox->createEvent($event);
        $outbox->createEvents([$event]);
        $outbox->createDispatchJob($job);
        $outbox->createDispatchJobs([$job]);
        $outbox->createAuditLog($audit);
        $outbox->createAuditLogs([$audit]);
        $outbox->createPush($push);
        $outbox->createPushes([$push]);
        $after = new \DateTimeImmutable('now', new \DateTimeZone('UTC'));

        $this->assertCount(8, $driver->rows);
        foreach ($driver->rows as $row) {
            $this->assertMatchesRegularExpression(self::UTC_MS, $row['created_at']);
            $this->assertSame($row['created_at'], $row['updated_at']);
            $at = \DateTimeImmutable::createFromFormat('Y-m-d H:i:s.v', $row['created_at'], new \DateTimeZone('UTC'));
            $this->assertNotFalse($at);
            $this->assertGreaterThanOrEqual((int) $before->format('Uv'), (int) $at->format('Uv'), $row['type']);
            $this->assertLessThanOrEqual((int) $after->format('Uv'), (int) $at->format('Uv'), $row['type']);
        }
    }

    public function test_sqlite_and_mysql_get_the_timestamp_as_it_is(): void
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
        $outbox = new OutboxManager(new DatabaseDriver(null), 'cli_1');
        DB::transaction(fn() => $outbox->createEvent(CreateEventDto::create('shop:orders:order:placed', ['a' => 1])));

        $row = DB::table('outbox_messages')->first();
        $this->assertMatchesRegularExpression(self::UTC_MS, $row->created_at);
    }

    /** Postgres: both the plain insert and the PUSH statement get `+00:00`. */
    public function test_postgres_gets_an_explicit_utc_offset(): void
    {
        $connection = \Mockery::mock(Connection::class);
        $connection->shouldReceive('transactionLevel')->andReturn(1);
        $connection->shouldReceive('getDriverName')->andReturn('pgsql');
        $connection->shouldReceive('getTablePrefix')->andReturn('');
        $pushBindings = [];
        $connection->shouldReceive('insert')->andReturnUsing(function (string $sql, array $bindings) use (&$pushBindings) {
            $pushBindings[] = $bindings;
            return true;
        });
        $plainRows = [];
        $table = \Mockery::mock();
        $table->shouldReceive('insert')->andReturnUsing(function (array $rows) use (&$plainRows) {
            $plainRows[] = $rows;
            return true;
        });
        $connection->shouldReceive('table')->with('outbox_messages')->andReturn($table);
        DB::shouldReceive('connection')->andReturn($connection);

        $outbox = new OutboxManager(new DatabaseDriver(null), 'cli_1');
        $outbox->createEvent(CreateEventDto::create('shop:orders:order:placed', ['a' => 1]));
        $outbox->createPush(CreatePushDto::create('shop:board', 'refresh', []));

        $withOffset = '/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}\.\d{3}\+00:00$/D';
        $this->assertMatchesRegularExpression($withOffset, $plainRows[0]['created_at']);
        $this->assertMatchesRegularExpression($withOffset, $plainRows[0]['updated_at']);
        $this->assertMatchesRegularExpression($withOffset, $pushBindings[0][5], 'push created_at');
        $this->assertMatchesRegularExpression($withOffset, $pushBindings[0][6], 'push updated_at');
    }

    public function test_with_utc_offset_appends_only_when_no_offset_is_present(): void
    {
        $this->assertSame('2026-12-01 10:15:02.481+00:00', DatabaseDriver::withUtcOffset('2026-12-01 10:15:02.481'));
        $this->assertSame('2026-12-01 10:15:02+00:00', DatabaseDriver::withUtcOffset('2026-12-01 10:15:02'));
        $this->assertSame('2026-12-01 10:15:02.481+00:00', DatabaseDriver::withUtcOffset('2026-12-01 10:15:02.481+00:00'));
        $this->assertSame('2026-12-01 12:15:02.481+02:00', DatabaseDriver::withUtcOffset('2026-12-01 12:15:02.481+02:00'));
        $this->assertSame('2026-12-01T10:15:02.481Z', DatabaseDriver::withUtcOffset('2026-12-01T10:15:02.481Z'));
    }

    /** MongoDB: no offset means UTC (not PHP's zone, as strtotime read it), milliseconds kept. */
    public function test_mongo_reads_the_timestamp_as_utc_with_milliseconds(): void
    {
        $expected = (int) (new \DateTimeImmutable('2026-12-01T10:15:02.481Z'))->format('Uv');
        $this->assertSame($expected, MongoDriver::epochMilliseconds('2026-12-01 10:15:02.481'));
        $this->assertSame($expected - 481, MongoDriver::epochMilliseconds('2026-12-01 10:15:02'));
        $this->assertSame($expected, MongoDriver::epochMilliseconds('2026-12-01 12:15:02.481+02:00'));
    }

    /** The published migration on SQLite: columns exist and default to the current time. */
    public function test_the_published_migration_runs_and_defaults_the_timestamps(): void
    {
        $migration = require __DIR__ . '/../../../database/migrations/2024_01_01_000000_create_outbox_messages_table.php';
        $migration->up();

        DB::table('outbox_messages')->insert(['id' => 'r1', 'type' => 'EVENT', 'payload' => '{}']);
        $row = DB::table('outbox_messages')->first();
        $this->assertNotNull($row->created_at);
        $this->assertNotNull($row->updated_at);

        $outbox = new OutboxManager(new DatabaseDriver(null), 'cli_1');
        DB::transaction(fn() => $outbox->createEvent(CreateEventDto::create('shop:orders:order:placed', ['a' => 1])));
        $stamped = DB::table('outbox_messages')->where('id', '!=', 'r1')->first();
        $this->assertMatchesRegularExpression(self::UTC_MS, $stamped->created_at, 'milliseconds are kept');

        $migration->down();
        $this->assertFalse(Schema::hasTable('outbox_messages'));
    }

    /**
     * What the published migration emits on MySQL and Postgres, without a server
     * (pretend mode). MySQL must carry the precision into the default:
     * CURRENT_TIMESTAMP(3), as DATETIME(3) refuses a plain CURRENT_TIMESTAMP default.
     */
    public function test_the_published_migration_sql_for_mysql_and_postgres(): void
    {
        $sql = [];
        foreach (['mysql', 'pgsql'] as $driver) {
            config(["database.connections.pretend_{$driver}" => [
                'driver' => $driver,
                'host' => '127.0.0.1',
                'port' => 1,
                'database' => 'none',
                'username' => 'none',
                'password' => '',
                'prefix' => '',
            ]]);
            config(['database.default' => "pretend_{$driver}"]);
            $migration = require __DIR__ . '/../../../database/migrations/2024_01_01_000000_create_outbox_messages_table.php';
            $log = DB::connection("pretend_{$driver}")->pretend(fn() => $migration->up());
            $sql[$driver] = implode("\n", array_column($log, 'query'));
        }
        config(['database.default' => 'testing']);

        $this->assertStringContainsString(
            '`created_at` datetime(3) not null default CURRENT_TIMESTAMP(3)',
            $sql['mysql'],
        );
        $this->assertStringContainsString(
            '`updated_at` datetime(3) not null default CURRENT_TIMESTAMP(3)',
            $sql['mysql'],
        );
        // TIMESTAMPTZ on Postgres, as the platform's DDL: the PUSH statement's
        // ::timestamptz cast would land in session local time in a column without one.
        $this->assertStringContainsString(
            '"created_at" timestamp(3) with time zone not null default CURRENT_TIMESTAMP',
            $sql['pgsql'],
        );
        $this->assertStringContainsString(
            '"updated_at" timestamp(3) with time zone not null default CURRENT_TIMESTAMP',
            $sql['pgsql'],
        );
    }
}

final class TimestampRecordingDriver implements OutboxDriver
{
    /** @var list<array<string, mixed>> */
    public array $rows = [];

    public function insert(array $message): void
    {
        $this->rows[] = $message;
    }

    public function insertBatch(array $messages): void
    {
        foreach ($messages as $message) {
            $this->rows[] = $message;
        }
    }
}
