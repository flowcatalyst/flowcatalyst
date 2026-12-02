<?php

declare(strict_types=1);

namespace FlowCatalyst\Exceptions;

/**
 * Thrown by {@see \FlowCatalyst\Webhook\Delivery} when a webhook body is not a
 * valid delivery envelope. The HTTP-style code (400) says the sender's body is
 * at fault; {@see self::reason()} is the machine-readable cause and
 * {@see self::field()} the offending member, when one applies.
 */
class DeliveryParseException extends FlowCatalystException
{
    public const INVALID_JSON = 'invalid_json';

    /** Valid JSON but not an object (typical of a data-only delivery). */
    public const NOT_OBJECT = 'not_object';

    /** id, type or attemptNumber is absent, null (or empty for id/type). */
    public const MISSING_FIELD = 'missing_field';

    /** A member has the wrong JSON type or value. */
    public const INVALID_FIELD = 'invalid_field';

    public static function invalidJson(string $detail): static
    {
        return self::make(self::INVALID_JSON, null, 'Delivery body is not valid JSON: ' . $detail);
    }

    public static function notObject(): static
    {
        return self::make(self::NOT_OBJECT, null, 'Delivery body is not a JSON object (is this a data-only delivery?).');
    }

    public static function missingField(string $field): static
    {
        return self::make(self::MISSING_FIELD, $field, "Delivery member '{$field}' is required.");
    }

    public static function invalidField(string $field, string $expected): static
    {
        return self::make(self::INVALID_FIELD, $field, "Delivery member '{$field}' must be {$expected}.");
    }

    /** One of INVALID_JSON, NOT_OBJECT, MISSING_FIELD, INVALID_FIELD. */
    public function reason(): string
    {
        return (string) ($this->context['reason'] ?? '');
    }

    /** The offending envelope member, or null when the whole body is at fault. */
    public function field(): ?string
    {
        return $this->context['field'] ?? null;
    }

    private static function make(string $reason, ?string $field, string $message): static
    {
        return new static($message, 400, null, ['reason' => $reason, 'field' => $field]);
    }
}
