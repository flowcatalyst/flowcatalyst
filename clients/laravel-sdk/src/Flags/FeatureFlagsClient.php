<?php

declare(strict_types=1);

namespace FlowCatalyst\Flags;

use FlowCatalyst\Client\FlowCatalystClient;
use Illuminate\Contracts\Cache\Repository as CacheRepository;
use Illuminate\Support\Facades\Log;
use InvalidArgumentException;
use Throwable;

/**
 * FlowCatalyst Feature Flags client for Laravel applications (InhanceMono, etc.):
 *
 * - Evaluates strictly locally in memory against an ETag-cached platform snapshot.
 * - Supports Laravel Cache (Redis/file/array) + per-request in-memory memoization.
 * - Fails closed to code-declared defaults on cold-start outage and retains the last
 *   known snapshot (staleIfError) on transient platform errors.
 * - Proxies delegated client-admin overrides with X-On-Behalf-Of.
 */
class FeatureFlagsClient
{
    private const DEFAULT_TTL_SECONDS = 30;
    private const STALE_TTL_SECONDS = 86400; // keep stale snapshot for 24h on platform outage

    /** @var array<string, FlagDefinition> */
    private array $definitions = [];

    /** @var array<string, mixed>|null */
    private ?array $memorySnapshot = null;

    private float $memoryLoadedAt = 0.0;

    private readonly string $appCode;

    public function __construct(
        private readonly FlowCatalystClient $client,
        ?string $appCode = null,
        private readonly ?CacheRepository $cache = null,
        private readonly int $ttlSeconds = self::DEFAULT_TTL_SECONDS,
        private readonly string $cachePrefix = 'flowcatalyst:flags:',
    ) {
        $resolved = $appCode ?? (string) (function_exists('config') ? config('flowcatalyst.application_code', '') : '');
        $this->appCode = $resolved;
    }

    /**
     * Register one or more code-declared flag definitions.
     */
    public function register(FlagDefinition ...$defs): self
    {
        foreach ($defs as $def) {
            if (isset($this->definitions[$def->key])) {
                throw new InvalidArgumentException("Duplicate feature flag definition '{$def->key}'");
            }
            $this->definitions[$def->key] = $def;
        }

        return $this;
    }

    /**
     * @return list<FlagDefinition>
     */
    public function definitions(): array
    {
        return array_values($this->definitions);
    }

    public function definition(string $key): ?FlagDefinition
    {
        return $this->definitions[$key] ?? null;
    }

    /**
     * Sync all registered code-declared flags to POST /api/applications/{appCode}/flags/sync.
     *
     * @return array<string, mixed>
     */
    public function sync(?string $appCode = null): array
    {
        $code = $this->requireAppCode($appCode);
        $items = array_map(
            static fn (FlagDefinition $d): array => $d->toSyncPayload(),
            array_values($this->definitions),
        );

        return $this->client->request(
            'POST',
            '/api/applications/' . rawurlencode($code) . '/flags/sync',
            ['json' => ['flags' => $items]],
            repeatable: true,
        );
    }

    /**
     * Fetch (or return cached) revisioned flag snapshot for this application.
     * Uses ETag / If-None-Match -> 304 and retains the last snapshot on platform error (staleIfError).
     *
     * @return array<string, mixed>|null
     */
    public function snapshot(?string $appCode = null, bool $forceRefresh = false): ?array
    {
        $code = $this->requireAppCode($appCode);
        $now = microtime(true);

        if (!$forceRefresh && $this->memorySnapshot !== null && ($now - $this->memoryLoadedAt) < $this->ttlSeconds) {
            return $this->memorySnapshot;
        }

        $cacheKey = $this->cachePrefix . $code;
        $cached = $this->readCache($cacheKey);
        if (!$forceRefresh && $cached !== null && ($now - (float) ($cached['checkedAt'] ?? 0)) < $this->ttlSeconds) {
            $this->memorySnapshot = $cached['snapshot'];
            $this->memoryLoadedAt = (float) $cached['checkedAt'];

            return $this->memorySnapshot;
        }

        $sinceRev = is_string($cached['snapshot']['revision'] ?? null)
            ? $cached['snapshot']['revision']
            : (is_string($this->memorySnapshot['revision'] ?? null) ? $this->memorySnapshot['revision'] : null);
        $ifNoneMatch = ($sinceRev !== null && $sinceRev !== '') ? '"' . trim($sinceRev, '"') . '"' : null;

        try {
            $resp = $this->client->getConditional(
                '/api/applications/' . rawurlencode($code) . '/flags/snapshot',
                $ifNoneMatch,
            );
            if ($resp['notModified']) {
                $snap = $cached['snapshot'] ?? $this->memorySnapshot;
            } else {
                $snap = $resp['data'];
            }
            if (is_array($snap)) {
                $this->memorySnapshot = $snap;
                $this->memoryLoadedAt = $now;
                $this->writeCache($cacheKey, ['snapshot' => $snap, 'checkedAt' => $now]);
            }

            return $this->memorySnapshot;
        } catch (Throwable $e) {
            // staleIfError + cold-start fail-closed resilience.
            if (class_exists(Log::class)) {
                try {
                    Log::warning('FlowCatalyst feature flags snapshot refresh failed; serving cached/default values', [
                        'application' => $code,
                        'error' => $e->getMessage(),
                    ]);
                } catch (Throwable) {
                    // logger unavailable in isolated unit tests
                }
            }
            $fallback = $cached['snapshot'] ?? $this->memorySnapshot;
            if (is_array($fallback)) {
                $this->memorySnapshot = $fallback;
                $this->memoryLoadedAt = $now;

                return $fallback;
            }

            return null;
        }
    }

    /**
     * Evaluate a registered flag against an explicit EvalContext.
     */
    public function evaluate(string $key, EvalContext $ctx): EvalResult
    {
        $def = $this->definitions[$key] ?? null;
        if ($def === null) {
            throw new InvalidArgumentException("Unknown feature flag '{$key}' (declare it via register() first)");
        }
        $snap = $this->snapshot();
        $indexed = FlagEvaluator::indexSnapshotFlags($snap);

        return FlagEvaluator::evaluate($def, $indexed[$key] ?? null, $ctx);
    }

    /**
     * Fast path for evaluating a BOOL flag.
     */
    public function enabled(string $key, EvalContext $ctx): bool
    {
        $res = $this->evaluate($key, $ctx);

        return is_bool($res->value) ? $res->value : false;
    }

    /**
     * Fast path for evaluating a closed ENUM flag.
     */
    public function variant(string $key, EvalContext $ctx): string
    {
        $res = $this->evaluate($key, $ctx);

        return is_string($res->value) ? $res->value : '';
    }

    /**
     * Evaluate all exposeToClient=true flags into a flat map safe for browser/mobile bootstrap.
     *
     * @return array{revision: string, flags: array<string, bool|string>}
     */
    public function evaluateClientExposed(EvalContext $ctx): array
    {
        return FlagEvaluator::evaluateClientExposed(
            array_values($this->definitions),
            $this->snapshot(),
            $ctx,
        );
    }

    /**
     * Set or update a client override (PUT /api/applications/{appCode}/flags/{key}/clients/{clientId}).
     *
     * @param array{clearValue?: bool, subRules?: list<array<string, mixed>>, locked?: bool} $options
     * @return array<string, mixed>
     */
    public function setClientOverride(
        string $key,
        string $clientId,
        bool|string|null $value,
        array $options = [],
        ?string $onBehalfOf = null,
        ?string $appCode = null,
    ): array {
        $code = $this->requireAppCode($appCode);
        $body = [];
        if (!empty($options['clearValue'])) {
            $body['clearValue'] = true;
        } elseif ($value !== null) {
            $body['value'] = $value;
        }
        if (array_key_exists('subRules', $options)) {
            $body['subRules'] = $options['subRules'];
        }
        if (array_key_exists('locked', $options)) {
            $body['locked'] = (bool) $options['locked'];
        }
        $reqOpts = ['json' => $body];
        if ($onBehalfOf !== null && $onBehalfOf !== '') {
            $reqOpts['headers'] = ['X-On-Behalf-Of' => $onBehalfOf];
        }
        $res = $this->client->request(
            'PUT',
            '/api/applications/' . rawurlencode($code) . '/flags/' . rawurlencode($key) . '/clients/' . rawurlencode($clientId),
            $reqOpts,
        );
        $this->invalidateLocalCache($code);

        return $res;
    }

    /**
     * Delete a client override (DELETE /api/applications/{appCode}/flags/{key}/clients/{clientId}).
     */
    public function deleteClientOverride(
        string $key,
        string $clientId,
        ?string $onBehalfOf = null,
        ?string $appCode = null,
    ): void {
        $code = $this->requireAppCode($appCode);
        $reqOpts = [];
        if ($onBehalfOf !== null && $onBehalfOf !== '') {
            $reqOpts['headers'] = ['X-On-Behalf-Of' => $onBehalfOf];
        }
        $this->client->request(
            'DELETE',
            '/api/applications/' . rawurlencode($code) . '/flags/' . rawurlencode($key) . '/clients/' . rawurlencode($clientId),
            $reqOpts,
        );
        $this->invalidateLocalCache($code);
    }

    /**
     * Clear the in-memory and shared cache entries for this application.
     */
    public function invalidateLocalCache(?string $appCode = null): void
    {
        $this->memorySnapshot = null;
        $this->memoryLoadedAt = 0.0;
        $code = $appCode ?? $this->appCode;
        if ($this->cache !== null && $code !== '') {
            $this->cache->forget($this->cachePrefix . $code);
        }
    }

    private function requireAppCode(?string $appCode): string
    {
        $code = $appCode ?? $this->appCode;
        if ($code === '') {
            throw new InvalidArgumentException('FlowCatalyst application code is required (set flowcatalyst.application_code or pass $appCode)');
        }

        return $code;
    }

    /**
     * @return array{snapshot: array<string, mixed>, checkedAt: float}|null
     */
    private function readCache(string $key): ?array
    {
        if ($this->cache === null) {
            return null;
        }
        $raw = $this->cache->get($key);

        return is_array($raw) && is_array($raw['snapshot'] ?? null) ? $raw : null;
    }

    /**
     * @param array{snapshot: array<string, mixed>, checkedAt: float} $payload
     */
    private function writeCache(string $key, array $payload): void
    {
        if ($this->cache === null) {
            return;
        }
        $this->cache->put($key, $payload, self::STALE_TTL_SECONDS);
    }
}
