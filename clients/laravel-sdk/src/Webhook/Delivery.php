<?php

declare(strict_types=1);

namespace FlowCatalyst\Webhook;

use DateTimeImmutable;
use DateTimeZone;
use FlowCatalyst\Exceptions\DeliveryParseException;
use Illuminate\Http\Request;

/**
 * The envelope FlowCatalyst POSTs to a webhook target: the delivery's identity
 * and routing metadata around the event payload in {@see self::$data}.
 *
 * Verify the signature first (WebhookValidator / the flowcatalyst.webhook
 * middleware), then parse the same raw body.
 *
 * NOT for data-only subscriptions: those receive the bare event payload with no
 * envelope, so use $request->json()->all() for them.
 *
 * Absent and null optional members both read as null; unknown members are
 * ignored.
 */
final class Delivery
{
    /**
     * @param string $id Dispatch job id; identical on every retry, so it is the idempotency key.
     * @param string $type Event type code, e.g. "orders:sales:order:placed".
     * @param int $attemptNumber 1 on the first attempt, growing with each retry (always >= 1).
     * @param ?DateTimeImmutable $time When the event was created (UTC), if sent.
     * @param mixed $data The event payload, decoded with json_decode(..., true): JSON objects become
     *                    associative arrays (so an empty object {} is []), numbers become int/float.
     *                    null when absent. It is a string when the stored payload was not valid JSON.
     */
    public function __construct(
        public readonly string $id,
        public readonly string $type,
        public readonly int $attemptNumber,
        public readonly ?DateTimeImmutable $time = null,
        public readonly ?string $dataContentType = null,
        public readonly ?string $source = null,
        public readonly ?string $subject = null,
        public readonly ?string $correlationId = null,
        public readonly ?string $messageGroup = null,
        public readonly ?string $clientId = null,
        public readonly ?string $clientCode = null,
        public readonly mixed $data = null,
    ) {}

    /**
     * Parse the raw request body.
     *
     * @throws DeliveryParseException
     */
    public static function fromJson(string $rawBody): self
    {
        try {
            $m = json_decode($rawBody, true, 512, JSON_THROW_ON_ERROR);
        } catch (\JsonException $e) {
            throw DeliveryParseException::invalidJson($e->getMessage());
        }

        if (!is_array($m) || !str_starts_with(ltrim($rawBody, " \t\r\n\xEF\xBB\xBF"), '{')) {
            throw DeliveryParseException::notObject();
        }

        $id = self::requiredString($m, 'id');
        $type = self::requiredString($m, 'type');

        $attempt = $m['attemptNumber'] ?? null;
        if ($attempt === null) {
            throw DeliveryParseException::missingField('attemptNumber');
        }
        if (!is_int($attempt) || $attempt < 1) {
            throw DeliveryParseException::invalidField('attemptNumber', 'an integer >= 1');
        }

        return new self(
            id: $id,
            type: $type,
            attemptNumber: $attempt,
            time: self::optionalTime($m),
            dataContentType: self::optionalString($m, 'dataContentType'),
            source: self::optionalString($m, 'source'),
            subject: self::optionalString($m, 'subject'),
            correlationId: self::optionalString($m, 'correlationId'),
            messageGroup: self::optionalString($m, 'messageGroup'),
            clientId: self::optionalString($m, 'clientId'),
            clientCode: self::optionalString($m, 'clientCode'),
            data: $m['data'] ?? null,
        );
    }

    /**
     * Parse the body of an incoming (already signature-verified) request.
     *
     * @throws DeliveryParseException
     */
    public static function fromRequest(Request $request): self
    {
        return self::fromJson($request->getContent());
    }

    /** @param array<string, mixed> $m */
    private static function requiredString(array $m, string $field): string
    {
        $v = $m[$field] ?? null;
        if ($v === null || $v === '') {
            throw DeliveryParseException::missingField($field);
        }
        if (!is_string($v)) {
            throw DeliveryParseException::invalidField($field, 'a string');
        }

        return $v;
    }

    /** @param array<string, mixed> $m */
    private static function optionalString(array $m, string $field): ?string
    {
        $v = $m[$field] ?? null;
        if ($v === null) {
            return null;
        }
        if (!is_string($v)) {
            throw DeliveryParseException::invalidField($field, 'a string');
        }

        return $v;
    }

    /** @param array<string, mixed> $m */
    private static function optionalTime(array $m): ?DateTimeImmutable
    {
        $s = self::optionalString($m, 'time');
        if ($s === null) {
            return null;
        }
        foreach (['Y-m-d\TH:i:s.vP', 'Y-m-d\TH:i:s.uP', 'Y-m-d\TH:i:sP'] as $fmt) {
            $t = DateTimeImmutable::createFromFormat($fmt, $s);
            $errs = DateTimeImmutable::getLastErrors();
            if ($t !== false && ($errs === false || ($errs['warning_count'] === 0 && $errs['error_count'] === 0))) {
                return $t->setTimezone(new DateTimeZone('UTC'));
            }
        }

        throw DeliveryParseException::invalidField('time', 'an RFC 3339 timestamp');
    }
}
