<?php

declare(strict_types=1);

namespace FlowCatalyst\Flags;

/**
 * Explicit evaluation context for feature flag evaluation (docs/contracts/flags.md §3).
 */
final class EvalContext
{
    /**
     * @param list<string> $roles
     * @param array<string, string> $attrs
     */
    public function __construct(
        public readonly string $client,
        public readonly ?string $principal = null,
        public readonly ?string $principalKind = null,
        public readonly ?string $tier = null,
        public readonly array $roles = [],
        public readonly array $attrs = [],
    ) {}

    public static function forClient(string $client): self
    {
        return new self(client: $client);
    }

    public static function platform(): self
    {
        return new self(client: '_platform');
    }

    public function withPrincipal(?string $principal, ?string $kind = null): self
    {
        return new self(
            client: $this->client,
            principal: $principal,
            principalKind: $kind ?? $this->principalKind,
            tier: $this->tier,
            roles: $this->roles,
            attrs: $this->attrs,
        );
    }

    public function withTier(?string $tier): self
    {
        return new self(
            client: $this->client,
            principal: $this->principal,
            principalKind: $this->principalKind,
            tier: $tier,
            roles: $this->roles,
            attrs: $this->attrs,
        );
    }

    /**
     * @param list<string> $roles
     */
    public function withRoles(array $roles): self
    {
        return new self(
            client: $this->client,
            principal: $this->principal,
            principalKind: $this->principalKind,
            tier: $this->tier,
            roles: array_values($roles),
            attrs: $this->attrs,
        );
    }

    public function withAttr(string $key, string $value): self
    {
        $attrs = $this->attrs;
        $attrs[$key] = $value;

        return new self(
            client: $this->client,
            principal: $this->principal,
            principalKind: $this->principalKind,
            tier: $this->tier,
            roles: $this->roles,
            attrs: $attrs,
        );
    }

    /**
     * @param array<string, string> $attrs
     */
    public function withAttrs(array $attrs): self
    {
        return new self(
            client: $this->client,
            principal: $this->principal,
            principalKind: $this->principalKind,
            tier: $this->tier,
            roles: $this->roles,
            attrs: array_merge($this->attrs, $attrs),
        );
    }
}
