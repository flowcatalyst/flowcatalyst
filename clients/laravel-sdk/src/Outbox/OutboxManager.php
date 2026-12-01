<?php

declare(strict_types=1);

namespace FlowCatalyst\Outbox;

use FlowCatalyst\Enums\MessageType;
use FlowCatalyst\Exceptions\OutboxException;
use FlowCatalyst\Exceptions\PushException;
use FlowCatalyst\Outbox\Contracts\OutboxDriver;
use FlowCatalyst\Outbox\Drivers\DatabaseDriver;
use FlowCatalyst\Outbox\DTOs\CreateAuditLogDto;
use FlowCatalyst\Outbox\DTOs\CreateDispatchJobDto;
use FlowCatalyst\Outbox\DTOs\CreateEventDto;
use FlowCatalyst\Outbox\DTOs\CreatePushDto;
use FlowCatalyst\Support\TsidGenerator;

class OutboxManager
{
    /**
     * @param string $clientId The outbox row's `client_id` (the platform client id).
     * @param string|null $clientCode The writer's client identifier: the default `clientCode`
     *        of a PUSH row whose push names none (`_platform` leaves it out, so the
     *        credential decides). Wired from `flowcatalyst.outbox.client_code`.
     */
    public function __construct(
        private readonly OutboxDriver $driver,
        private readonly string $clientId,
        private readonly ?string $clientCode = null,
    ) {}

    /**
     * Create a DatabaseDriver for a specific connection.
     *
     * Useful for writing outbox messages to a different database connection
     * than the default one configured in the service provider.
     *
     * @param bool|null $warnOutsideTransaction Whether a write outside a transaction
     *        logs a warning. Null (the default) takes
     *        `flowcatalyst.outbox.warn_outside_transaction` (true when unset).
     */
    public static function driverForConnection(
        ?string $connection,
        string $table = 'outbox_messages',
        ?bool $warnOutsideTransaction = null,
    ): DatabaseDriver {
        return new DatabaseDriver(
            $connection,
            $table,
            warnOutsideTransaction: $warnOutsideTransaction
                ?? (bool) config('flowcatalyst.outbox.warn_outside_transaction', true),
        );
    }

    /**
     * Create an event in the outbox.
     *
     * @return string The generated message ID (TSID)
     * @throws OutboxException
     */
    public function createEvent(CreateEventDto $event, ?OutboxDriver $driver = null): string
    {
        $this->ensureClientId();
        $activeDriver = $driver ?? $this->driver;

        $id = TsidGenerator::generate();
        $payload = json_encode($event->toPayload($id));
        $now = self::now();

        $message = $this->buildMessage(
            $id,
            MessageType::EVENT,
            $event->messageGroup,
            $payload,
            !empty($event->headers) ? $event->headers : null,
            $now,
        );

        $activeDriver->insert($message);

        return $id;
    }

    /**
     * Create a dispatch job in the outbox.
     *
     * @return string The generated message ID (TSID)
     * @throws OutboxException
     */
    public function createDispatchJob(CreateDispatchJobDto $job, ?OutboxDriver $driver = null): string
    {
        $this->ensureClientId();
        $activeDriver = $driver ?? $this->driver;

        $id = TsidGenerator::generate();
        $payload = json_encode($job->toPayload());
        $now = self::now();

        $message = $this->buildMessage(
            $id,
            MessageType::DISPATCH_JOB,
            $job->messageGroup,
            $payload,
            null,
            $now,
        );

        $activeDriver->insert($message);

        return $id;
    }

    /**
     * Create multiple events in the outbox (batch).
     *
     * @param CreateEventDto[] $events
     * @return string[] The generated message IDs (TSIDs)
     * @throws OutboxException
     */
    public function createEvents(array $events, ?OutboxDriver $driver = null): array
    {
        if (empty($events)) {
            return [];
        }

        $this->ensureClientId();
        $activeDriver = $driver ?? $this->driver;

        $messages = [];
        $ids = [];
        $now = self::now();

        foreach ($events as $event) {
            $id = TsidGenerator::generate();
            $ids[] = $id;

            $payload = json_encode($event->toPayload($id));

            $messages[] = $this->buildMessage(
                $id,
                MessageType::EVENT,
                $event->messageGroup,
                $payload,
                !empty($event->headers) ? $event->headers : null,
                $now,
            );
        }

        $activeDriver->insertBatch($messages);

        return $ids;
    }

    /**
     * Create multiple dispatch jobs in the outbox (batch).
     *
     * @param CreateDispatchJobDto[] $jobs
     * @return string[] The generated message IDs (TSIDs)
     * @throws OutboxException
     */
    public function createDispatchJobs(array $jobs, ?OutboxDriver $driver = null): array
    {
        if (empty($jobs)) {
            return [];
        }

        $this->ensureClientId();
        $activeDriver = $driver ?? $this->driver;

        $messages = [];
        $ids = [];
        $now = self::now();

        foreach ($jobs as $job) {
            $id = TsidGenerator::generate();
            $ids[] = $id;

            $payload = json_encode($job->toPayload());

            $messages[] = $this->buildMessage(
                $id,
                MessageType::DISPATCH_JOB,
                $job->messageGroup,
                $payload,
                null,
                $now,
            );
        }

        $activeDriver->insertBatch($messages);

        return $ids;
    }

    /**
     * Create an audit log in the outbox.
     *
     * @return string The generated message ID (TSID)
     * @throws OutboxException
     */
    public function createAuditLog(CreateAuditLogDto $auditLog, ?OutboxDriver $driver = null): string
    {
        $this->ensureClientId();
        $activeDriver = $driver ?? $this->driver;

        $id = TsidGenerator::generate();
        $payload = json_encode($auditLog->toPayload());
        $now = self::now();

        $message = $this->buildMessage(
            $id,
            MessageType::AUDIT_LOG,
            null,
            $payload,
            !empty($auditLog->headers) ? $auditLog->headers : null,
            $now,
        );

        $activeDriver->insert($message);

        return $id;
    }

    /**
     * Create multiple audit logs in the outbox (batch).
     *
     * @param CreateAuditLogDto[] $auditLogs
     * @return string[] The generated message IDs (TSIDs)
     * @throws OutboxException
     */
    public function createAuditLogs(array $auditLogs, ?OutboxDriver $driver = null): array
    {
        if (empty($auditLogs)) {
            return [];
        }

        $this->ensureClientId();
        $activeDriver = $driver ?? $this->driver;

        $messages = [];
        $ids = [];
        $now = self::now();

        foreach ($auditLogs as $auditLog) {
            $id = TsidGenerator::generate();
            $ids[] = $id;

            $payload = json_encode($auditLog->toPayload());

            $messages[] = $this->buildMessage(
                $id,
                MessageType::AUDIT_LOG,
                null,
                $payload,
                !empty($auditLog->headers) ? $auditLog->headers : null,
                $now,
            );
        }

        $activeDriver->insertBatch($messages);

        return $ids;
    }

    /**
     * Create a push in the outbox. Written in the caller's database transaction
     * (wrap the call in `DB::transaction`), so the clients are told of a change
     * only if it commits.
     *
     * The push is validated first, so one the platform would refuse terminally
     * is never stored. On Postgres the `DatabaseDriver` also NOTIFYs the
     * platform's outbox processor in the same statement, so it delivers at
     * commit; on MySQL and MongoDB the processor's poll delivers the row.
     *
     * @return string The row id, which is also the push's `pushId`
     * @throws PushException when the push is invalid
     * @throws OutboxException
     */
    public function createPush(CreatePushDto $push, ?OutboxDriver $driver = null): string
    {
        $this->ensureClientId();
        $activeDriver = $driver ?? $this->driver;

        $message = $this->buildPushMessage($push, self::now());
        $activeDriver->insert($message);

        return $message['id'];
    }

    /**
     * Create several pushes in the outbox (batch). Every push is validated
     * before any is written.
     *
     * @param CreatePushDto[] $pushes
     * @return string[] The row ids, in order
     * @throws PushException when a push is invalid
     * @throws OutboxException
     */
    public function createPushes(array $pushes, ?OutboxDriver $driver = null): array
    {
        if (empty($pushes)) {
            return [];
        }

        $this->ensureClientId();
        $activeDriver = $driver ?? $this->driver;

        $now = self::now();
        $messages = array_map(fn(CreatePushDto $push) => $this->buildPushMessage($push, $now), array_values($pushes));

        $activeDriver->insertBatch($messages);

        return array_column($messages, 'id');
    }

    /**
     * Get the underlying driver.
     */
    public function driver(): OutboxDriver
    {
        return $this->driver;
    }

    /**
     * @return array{id: string, type: string, message_group: string|null, payload: string, status: int, created_at: string, updated_at: string, client_id: string, payload_size: int, headers: array|null}
     */
    private function buildPushMessage(CreatePushDto $push, string $now): array
    {
        $id = $push->id !== null && $push->id !== '' ? $push->id : TsidGenerator::generate();

        return $this->buildMessage(
            $id,
            MessageType::PUSH,
            $push->resolvedMessageGroup(),
            $push->toPayloadJson($id, $this->clientCode),
            null,
            $now,
        );
    }

    /**
     * Build an outbox message array matching the outbox poller's schema.
     *
     * Status is integer 0 (PENDING), not a string.
     * The processor manages all other status transitions.
     */
    private function buildMessage(
        string $id,
        MessageType $type,
        ?string $messageGroup,
        string $payload,
        ?array $headers,
        string $now,
    ): array {
        return [
            'id' => $id,
            'type' => $type->value,
            'message_group' => $messageGroup,
            'payload' => $payload,
            'status' => 0,
            'created_at' => $now,
            'updated_at' => $now,
            'client_id' => $this->clientId,
            'payload_size' => strlen($payload),
            'headers' => $headers,
        ];
    }

    /**
     * The row's `created_at` / `updated_at`: the current time in UTC with
     * milliseconds (`2026-12-01 10:15:02.481`), whatever PHP's default time
     * zone is. The platform's poller reads the table in UTC sessions, and the
     * published table is DATETIME(3). The string carries no offset; the
     * database driver adds `+00:00` on Postgres (where a TIMESTAMPTZ column
     * would otherwise read it in the session's time zone).
     */
    private static function now(): string
    {
        return (new \DateTimeImmutable('now', new \DateTimeZone('UTC')))->format('Y-m-d H:i:s.v');
    }

    /**
     * Ensure client ID is configured.
     *
     * @throws OutboxException
     */
    private function ensureClientId(): void
    {
        if (empty($this->clientId)) {
            throw OutboxException::missingClientId();
        }
    }
}
