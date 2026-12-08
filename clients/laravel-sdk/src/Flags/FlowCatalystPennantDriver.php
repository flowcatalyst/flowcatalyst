<?php

declare(strict_types=1);

namespace FlowCatalyst\Flags;

use Closure;
use InvalidArgumentException;

/**
 * Laravel Pennant-compatible driver backed by {@see FeatureFlagsClient}.
 *
 * Implements the full Laravel Pennant Driver method surface (`define`, `defined`,
 * `getAll`, `get`, `set`, `setForAllScopes`, `delete`, `purge`) without requiring
 * `laravel/pennant` as a mandatory Composer dependency. Register in a ServiceProvider:
 *
 *   Feature::extend('flowcatalyst', fn ($app, array $config) => new FlowCatalystPennantDriver(
 *       $app->make(FeatureFlagsClient::class),
 *       fn (mixed $scope): EvalContext => ...
 *   ));
 */
class FlowCatalystPennantDriver
{
    /** @var Closure(mixed): EvalContext */
    private readonly Closure $scopeResolver;

    /** @var array<string, callable> */
    private array $localResolvers = [];

    /**
     * @param (callable(mixed): EvalContext)|null $scopeResolver Maps a Pennant scope (User, Tenant, string, or null) to an EvalContext.
     */
    public function __construct(
        private readonly FeatureFlagsClient $flags,
        ?callable $scopeResolver = null,
    ) {
        $this->scopeResolver = $scopeResolver !== null
            ? Closure::fromCallable($scopeResolver)
            : self::defaultScopeResolver();
    }

    public function define(string $feature, callable $resolver): void
    {
        $this->localResolvers[$feature] = $resolver;
    }

    /**
     * @return list<string>
     */
    public function defined(): array
    {
        $keys = array_map(static fn (FlagDefinition $d): string => $d->key, $this->flags->definitions());
        foreach (array_keys($this->localResolvers) as $key) {
            if (!in_array($key, $keys, true)) {
                $keys[] = $key;
            }
        }

        return $keys;
    }

    /**
     * @param array<string, list<mixed>> $features
     * @return array<string, list<mixed>>
     */
    public function getAll(array $features): array
    {
        $results = [];
        foreach ($features as $feature => $scopes) {
            $results[$feature] = [];
            foreach ($scopes as $scope) {
                $results[$feature][] = $this->get($feature, $scope);
            }
        }

        return $results;
    }

    public function get(string $feature, mixed $scope): mixed
    {
        if ($this->flags->definition($feature) !== null) {
            $ctx = ($this->scopeResolver)($scope);

            return $this->flags->evaluate($feature, $ctx)->value;
        }
        if (isset($this->localResolvers[$feature])) {
            return ($this->localResolvers[$feature])($scope);
        }

        return false;
    }

    public function set(string $feature, mixed $scope, mixed $value): void
    {
        if (!is_bool($value) && !is_string($value)) {
            throw new InvalidArgumentException("FlowCatalyst feature flags only accept boolean or enum string values for '{$feature}'");
        }
        $ctx = ($this->scopeResolver)($scope);
        $this->flags->setClientOverride($feature, $ctx->client, $value, onBehalfOf: $ctx->principal);
    }

    public function setForAllScopes(string $feature, mixed $value): void
    {
        throw new InvalidArgumentException(
            "Global updates for '{$feature}' must be made by a platform operator in FlowCatalyst Console (PATCH /api/applications/{app}/flags/{key})"
        );
    }

    public function delete(string $feature, mixed $scope): void
    {
        $ctx = ($this->scopeResolver)($scope);
        $this->flags->deleteClientOverride($feature, $ctx->client, onBehalfOf: $ctx->principal);
    }

    /**
     * @param list<string>|null $features
     */
    public function purge(?array $features): void
    {
        $this->flags->invalidateLocalCache();
    }

    /**
     * Default scope resolver supporting EvalContext, strings (client ID/slug), objects with
     * `flowcatalystEvalContext()`, `flowcatalystClientId()`, `client_id`, `client_code`, or null.
     *
     * @return Closure(mixed): EvalContext
     */
    private static function defaultScopeResolver(): Closure
    {
        return static function (mixed $scope): EvalContext {
            if ($scope instanceof EvalContext) {
                return $scope;
            }
            if ($scope === null || $scope === '') {
                return EvalContext::platform();
            }
            if (is_string($scope)) {
                return EvalContext::forClient($scope);
            }
            if (is_object($scope)) {
                if (method_exists($scope, 'flowcatalystEvalContext')) {
                    $ctx = $scope->flowcatalystEvalContext();
                    if ($ctx instanceof EvalContext) {
                        return $ctx;
                    }
                }
                if (method_exists($scope, 'flowcatalystClientId')) {
                    return EvalContext::forClient((string) $scope->flowcatalystClientId());
                }
                foreach (['client_id', 'client_code', 'tenant_id', 'identifier'] as $prop) {
                    if (isset($scope->{$prop}) && is_string($scope->{$prop}) && $scope->{$prop} !== '') {
                        $ctx = EvalContext::forClient($scope->{$prop});
                        if (isset($scope->id) && (is_string($scope->id) || is_int($scope->id))) {
                            $ctx = $ctx->withPrincipal((string) $scope->id, 'USER');
                        }

                        return $ctx;
                    }
                }
            }

            return EvalContext::platform();
        };
    }
}
