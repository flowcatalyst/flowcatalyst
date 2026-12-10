<?php

declare(strict_types=1);

namespace FlowCatalyst\Outbox\DTOs;

use FlowCatalyst\Outbox\QualifiedCode;

/**
 * DTO for creating an event in the outbox.
 *
 * `$data` is the event's payload: an array (JSON-encoded when the payload is
 * built) or a string that already holds the JSON, sent as it is with no
 * decode and re-encode (so its key order, number spelling and escaping are
 * kept). A string that is not valid JSON is refused.
 *
 * `$time` is when the event happened, sent as `time` (RFC 3339, UTC,
 * milliseconds). Unset, the platform stamps the event when it accepts it.
 */
class CreateEventDto
{
    /**
     * @param array<string, mixed>|string $data Event payload data, or its JSON already serialized
     * @param array<array{key: string, value: string}> $contextData Additional context
     * @param array<string, mixed> $headers Optional headers
     * @param \DateTimeInterface|null $time When the event happened (sent as `time`)
     *
     * @throws \InvalidArgumentException when $data is a string that is not valid JSON
     */
    public function __construct(
        public readonly string $type,
        public readonly array|string $data,
        public readonly ?string $source = null,
        public readonly ?string $subject = null,
        public readonly ?string $correlationId = null,
        public readonly ?string $causationId = null,
        public readonly ?string $deduplicationId = null,
        public readonly ?string $messageGroup = null,
        public readonly ?string $clientCode = null,
        public readonly array $contextData = [],
        public readonly array $headers = [],
        public readonly ?\DateTimeInterface $time = null,
    ) {
        QualifiedCode::assert($this->type, 'Event type');

        if (is_string($this->data)) {
            // json_validate (PHP 8.3+) checks without building the value.
            $valid = function_exists('json_validate')
                ? json_validate($this->data)
                : (json_decode($this->data) !== null || json_last_error() === JSON_ERROR_NONE);
            if (!$valid) {
                throw new \InvalidArgumentException('Event data is not valid JSON: ' . json_last_error_msg());
            }
        }
    }

    /**
     * Create a new event DTO.
     *
     * @param array<string, mixed>|string $data The payload (JSON-encoded if an array; a string
     *        is the JSON itself, passed through unchanged)
     */
    public static function create(string $type, array|string $data): self
    {
        return new self(
            type: $type,
            data: $data,
        );
    }

    /**
     * A copy with the given fields replaced. Every wither goes through here,
     * so none can forget a field.
     *
     * @param array<string, mixed> $changes constructor argument name => value
     */
    private function with(array $changes): self
    {
        return new self(...array_merge(get_object_vars($this), $changes));
    }

    /**
     * Set when the event happened, sent as `time` (RFC 3339 in UTC with
     * milliseconds, whatever the value's own time zone).
     */
    public function withTime(\DateTimeInterface $time): self
    {
        return $this->with(['time' => $time]);
    }

    /**
     * Add a correlation ID.
     */
    public function withCorrelationId(string $correlationId): self
    {
        return $this->with(['correlationId' => $correlationId]);
    }

    /**
     * Add a causation ID.
     */
    public function withCausationId(string $causationId): self
    {
        return $this->with(['causationId' => $causationId]);
    }

    /**
     * Add a deduplication ID.
     */
    public function withDeduplicationId(string $deduplicationId): self
    {
        return $this->with(['deduplicationId' => $deduplicationId]);
    }

    /**
     * Add a source.
     */
    public function withSource(string $source): self
    {
        return $this->with(['source' => $source]);
    }

    /**
     * Add a subject.
     */
    public function withSubject(string $subject): self
    {
        return $this->with(['subject' => $subject]);
    }

    /**
     * Add a message group for ordering.
     */
    public function withMessageGroup(string $messageGroup): self
    {
        return $this->with(['messageGroup' => $messageGroup]);
    }

    /**
     * Set the FlowCatalyst client (by code) this event belongs to. The platform
     * resolves the code to a client id at ingest.
     * `_platform` (CreatePushDto::PLATFORM_CLIENT_CODE) names no client and is left out.
     */
    public function withClientCode(string $clientCode): self
    {
        return $this->with(['clientCode' => $clientCode]);
    }

    /**
     * Add headers.
     */
    public function withHeaders(array $headers): self
    {
        return $this->with(['headers' => array_merge($this->headers, $headers)]);
    }

    /**
     * Add context data.
     */
    public function withContextData(array $contextData): self
    {
        return $this->with(['contextData' => array_merge($this->contextData, $contextData)]);
    }

    /**
     * Build the event payload for the outbox.
     *
     * Without an explicit deduplicationId the outbox row's id ($rowId) is used, so a
     * batch the outbox processor sends again after a lost response does not create a
     * second event.
     */
    public function toPayload(?string $rowId = null): array
    {
        return array_filter([
            'specVersion' => '1.0',
            'type' => $this->type,
            'source' => $this->source,
            'subject' => $this->subject,
            'time' => $this->time !== null
                ? \DateTimeImmutable::createFromInterface($this->time)
                    ->setTimezone(new \DateTimeZone('UTC'))
                    ->format('Y-m-d\\TH:i:s.v\\Z')
                : null,
            'data' => is_string($this->data) ? $this->data : json_encode($this->data),
            'correlationId' => $this->correlationId,
            'causationId' => $this->causationId,
            'deduplicationId' => $this->deduplicationId === null || trim($this->deduplicationId) === ''
                ? $rowId
                : $this->deduplicationId,
            'messageGroup' => $this->messageGroup,
            // The platform's own context names no client (write-path contract section 7).
            'clientCode' => $this->clientCode === CreatePushDto::PLATFORM_CLIENT_CODE ? null : $this->clientCode,
            'contextData' => !empty($this->contextData) ? $this->contextData : null,
        ], fn($v) => $v !== null);
    }
}
