<?php

declare(strict_types=1);

namespace FlowCatalyst\Flags;

use InvalidArgumentException;

/**
 * Immutable code-declared feature flag definition (docs/contracts/flags.md §2).
 *
 * Value types are strictly BOOL and closed ENUM only.
 */
final class FlagDefinition
{
    public const TYPE_BOOL = 'BOOL';
    public const TYPE_ENUM = 'ENUM';

    public const LIFECYCLE_RELEASE = 'RELEASE';
    public const LIFECYCLE_EXPERIMENT = 'EXPERIMENT';
    public const LIFECYCLE_KILL_SWITCH = 'KILL_SWITCH';
    public const LIFECYCLE_PERMANENT = 'PERMANENT';

    public const GOVERNANCE_OPERATORS_ONLY = 'OPERATORS_ONLY';
    public const GOVERNANCE_CLIENT_MANAGED = 'CLIENT_MANAGED';

    private const KEY_PATTERN = '/^[a-z][a-z0-9._-]{0,99}$/';
    private const ENUM_PATTERN = '/^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$/';

    /**
     * @param list<string> $allowedValues
     */
    public function __construct(
        public readonly string $key,
        public readonly string $valueType,
        public readonly bool|string $defaultValue,
        public readonly array $allowedValues = [],
        public readonly string $description = '',
        public readonly string $lifecycle = self::LIFECYCLE_RELEASE,
        public readonly string $governance = self::GOVERNANCE_OPERATORS_ONLY,
        public readonly bool $exposeToClient = false,
        public readonly ?string $reviewAfter = null,
    ) {
        if (!self::isValidKey($key)) {
            throw new InvalidArgumentException("Invalid feature flag key '{$key}'");
        }
        if (mb_strlen($description) > 500) {
            throw new InvalidArgumentException("Description for flag '{$key}' exceeds 500 characters");
        }
        if ($valueType === self::TYPE_BOOL) {
            if (!is_bool($defaultValue)) {
                throw new InvalidArgumentException("BOOL flag '{$key}' requires a boolean defaultValue");
            }
            if ($allowedValues !== []) {
                throw new InvalidArgumentException("BOOL flag '{$key}' must not declare allowedValues");
            }
        } elseif ($valueType === self::TYPE_ENUM) {
            if (!is_string($defaultValue)) {
                throw new InvalidArgumentException("ENUM flag '{$key}' requires a string defaultValue");
            }
            if ($allowedValues === []) {
                throw new InvalidArgumentException("ENUM flag '{$key}' requires non-empty allowedValues");
            }
            $seen = [];
            foreach ($allowedValues as $variant) {
                if (!is_string($variant) || !self::isValidEnumValue($variant)) {
                    throw new InvalidArgumentException("ENUM flag '{$key}' has invalid variant '{$variant}'");
                }
                if (isset($seen[$variant])) {
                    throw new InvalidArgumentException("ENUM flag '{$key}' has duplicate variant '{$variant}'");
                }
                $seen[$variant] = true;
            }
            if (!isset($seen[$defaultValue])) {
                throw new InvalidArgumentException("ENUM flag '{$key}' default '{$defaultValue}' is not in allowedValues");
            }
        } else {
            throw new InvalidArgumentException("Unsupported flag valueType '{$valueType}' (only BOOL and ENUM are allowed)");
        }
    }

    public static function bool(
        string $key,
        bool $default = false,
        string $description = '',
        string $lifecycle = self::LIFECYCLE_RELEASE,
        string $governance = self::GOVERNANCE_OPERATORS_ONLY,
        bool $exposeToClient = false,
        ?string $reviewAfter = null,
    ): self {
        return new self(
            key: $key,
            valueType: self::TYPE_BOOL,
            defaultValue: $default,
            allowedValues: [],
            description: $description,
            lifecycle: $lifecycle,
            governance: $governance,
            exposeToClient: $exposeToClient,
            reviewAfter: $reviewAfter,
        );
    }

    /**
     * @param list<string> $allowedValues
     */
    public static function enum(
        string $key,
        string $default,
        array $allowedValues,
        string $description = '',
        string $lifecycle = self::LIFECYCLE_RELEASE,
        string $governance = self::GOVERNANCE_OPERATORS_ONLY,
        bool $exposeToClient = false,
        ?string $reviewAfter = null,
    ): self {
        return new self(
            key: $key,
            valueType: self::TYPE_ENUM,
            defaultValue: $default,
            allowedValues: array_values($allowedValues),
            description: $description,
            lifecycle: $lifecycle,
            governance: $governance,
            exposeToClient: $exposeToClient,
            reviewAfter: $reviewAfter,
        );
    }

    public static function isValidKey(string $key): bool
    {
        return preg_match(self::KEY_PATTERN, $key) === 1;
    }

    public static function isValidEnumValue(string $variant): bool
    {
        return preg_match(self::ENUM_PATTERN, $variant) === 1;
    }

    public function offValue(): bool|string
    {
        return $this->valueType === self::TYPE_BOOL ? false : $this->defaultValue;
    }

    public function isValidValue(mixed $value): bool
    {
        if ($this->valueType === self::TYPE_BOOL) {
            return is_bool($value);
        }

        return is_string($value) && in_array($value, $this->allowedValues, true);
    }

    /**
     * @return array<string, mixed>
     */
    public function toSyncPayload(): array
    {
        $payload = [
            'key' => $this->key,
            'valueType' => $this->valueType,
            'defaultValue' => $this->defaultValue,
            'lifecycle' => $this->lifecycle,
            'governance' => $this->governance,
        ];
        if ($this->allowedValues !== []) {
            $payload['allowedValues'] = $this->allowedValues;
        }
        if ($this->description !== '') {
            $payload['description'] = $this->description;
        }
        if ($this->exposeToClient) {
            $payload['exposeToClient'] = true;
        }
        if ($this->reviewAfter !== null && $this->reviewAfter !== '') {
            $payload['reviewAfter'] = $this->reviewAfter;
        }

        return $payload;
    }
}
