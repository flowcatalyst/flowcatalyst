<?php

declare(strict_types=1);

namespace FlowCatalyst\Tests\Unit;

use FlowCatalyst\Client\Auth\TokenProviderInterface;
use FlowCatalyst\Client\FlowCatalystClient;
use FlowCatalyst\Flags\EvalContext;
use FlowCatalyst\Flags\FeatureFlagsClient;
use FlowCatalyst\Flags\FlagDefinition;
use FlowCatalyst\Flags\FlagEvaluator;
use FlowCatalyst\Flags\FlowCatalystPennantDriver;
use GuzzleHttp\Client as GuzzleClient;
use GuzzleHttp\Handler\MockHandler;
use GuzzleHttp\HandlerStack;
use GuzzleHttp\Middleware;
use GuzzleHttp\Psr7\Response;
use Illuminate\Cache\ArrayStore;
use Illuminate\Cache\Repository as CacheRepository;
use PHPUnit\Framework\TestCase;
use ReflectionProperty;

class FeatureFlagsTest extends TestCase
{
    public function testConformanceVectors(): void
    {
        $path = __DIR__ . '/../Fixtures/flags-evaluation.json';
        $vectors = json_decode((string) file_get_contents($path), true, 512, JSON_THROW_ON_ERROR);

        foreach ($vectors['keyCases'] as $tc) {
            $this->assertSame(
                $tc['valid'],
                FlagDefinition::isValidKey($tc['key']),
                "keyCases failed for '{$tc['key']}'"
            );
        }

        foreach ($vectors['enumValueCases'] as $tc) {
            $this->assertSame(
                $tc['valid'],
                FlagDefinition::isValidEnumValue($tc['value']),
                "enumValueCases failed for '{$tc['value']}'"
            );
        }

        foreach ($vectors['evalCases'] as $tc) {
            $d = $tc['flag'];
            $def = $d['valueType'] === 'BOOL'
                ? FlagDefinition::bool($d['key'], (bool) $d['defaultValue'])
                : FlagDefinition::enum($d['key'], (string) $d['defaultValue'], $d['allowedValues']);

            $c = $tc['evalCtx'];
            $ctx = new EvalContext(
                client: (string) ($c['client'] ?? ''),
                principal: isset($c['principal']) && $c['principal'] !== '' ? (string) $c['principal'] : null,
                principalKind: isset($c['principalKind']) && $c['principalKind'] !== '' ? (string) $c['principalKind'] : null,
                tier: isset($c['tier']) && $c['tier'] !== '' ? (string) $c['tier'] : null,
                roles: $c['roles'] ?? [],
                attrs: $c['attrs'] ?? [],
            );

            $res = FlagEvaluator::evaluate($def, $tc['state'], $ctx);
            $this->assertSame($tc['expect']['value'], $res->value, "value mismatch on case '{$tc['name']}'");
            $this->assertSame($tc['expect']['reason'], $res->reason, "reason mismatch on case '{$tc['name']}'");
            $expectedRule = $tc['expect']['ruleId'] ?? '';
            $this->assertSame($expectedRule, $res->ruleId ?? '', "ruleId mismatch on case '{$tc['name']}'");
        }

        foreach ($vectors['exposedCases'] as $ce) {
            $defs = [];
            foreach ($ce['flags'] as $d) {
                $defs[] = $d['valueType'] === 'BOOL'
                    ? FlagDefinition::bool($d['key'], (bool) $d['defaultValue'], exposeToClient: (bool) ($d['exposeToClient'] ?? false))
                    : FlagDefinition::enum($d['key'], (string) $d['defaultValue'], $d['allowedValues'], exposeToClient: (bool) ($d['exposeToClient'] ?? false));
            }
            $ctx = new EvalContext(client: (string) $ce['evalCtx']['client']);
            $got = FlagEvaluator::evaluateClientExposed($defs, $ce['snapshot'], $ctx);
            $this->assertSame($ce['snapshot']['revision'], $got['revision']);
            $this->assertSame($ce['expect'], $got['flags']);
        }
    }

    public function testClientEtagCachingStaleIfErrorSyncAndPennantDriver(): void
    {
        $history = [];
        $snap1 = json_encode([
            'application' => 'integral',
            'revision' => '7',
            'flags' => [
                [
                    'key' => 'yard.bay-allocation',
                    'valueType' => 'BOOL',
                    'killed' => false,
                    'defaultValue' => null,
                    'salt' => 's1',
                    'clientOverrides' => [
                        'clt_0ACME' => [
                            'clientIdentifier' => 'acme',
                            'locked' => false,
                            'value' => true,
                        ],
                    ],
                ],
            ],
        ], JSON_THROW_ON_ERROR);

        $mock = new MockHandler([
            // 1. Initial snapshot load -> 200 with ETag
            new Response(200, ['Content-Type' => 'application/json', 'ETag' => '"7"'], $snap1),
            // 2. Forced refresh -> 304 Not Modified
            new Response(304, ['ETag' => '"7"']),
            // 3. Forced refresh during outage -> 503 (staleIfError keeps snapshot)
            new Response(503, ['Content-Type' => 'application/json'], '{"error":"UNAVAILABLE"}'),
            // 4. Sync definitions -> 200
            new Response(200, ['Content-Type' => 'application/json'], '{"applicationCode":"integral","created":1,"updated":0,"orphaned":0,"syncedKeys":["yard.bay-allocation"],"revision":"7"}'),
            // 5. Pennant set override -> 200 (explicit false)
            new Response(200, ['Content-Type' => 'application/json'], '{"id":"ffo_1","value":false}'),
        ]);

        $stack = HandlerStack::create($mock);
        $stack->push(Middleware::history($history));
        $guzzle = new GuzzleClient(['handler' => $stack, 'http_errors' => false]);

        $tokens = new class implements TokenProviderInterface {
            public function getAccessToken(): string
            {
                return 'test-token';
            }

            public function refreshToken(): string
            {
                return 'test-token';
            }

            public function clearToken(): void {}
        };

        $fc = new FlowCatalystClient($tokens, 'https://platform.test');
        $prop = new ReflectionProperty(FlowCatalystClient::class, 'httpClient');
        $prop->setValue($fc, $guzzle);

        $cache = new CacheRepository(new ArrayStore());
        $flags = (new FeatureFlagsClient($fc, 'integral', $cache, ttlSeconds: 60))
            ->register(FlagDefinition::bool(
                'yard.bay-allocation',
                false,
                description: 'Enable automated bay allocation',
                governance: FlagDefinition::GOVERNANCE_CLIENT_MANAGED,
                exposeToClient: true,
            ));

        // 1. Evaluates via clientIdentifier alias ("acme" -> clt_0ACME)
        $this->assertTrue($flags->enabled('yard.bay-allocation', EvalContext::forClient('acme')));
        $this->assertFalse($flags->enabled('yard.bay-allocation', EvalContext::forClient('beta')));

        // 2. Forced refresh sends If-None-Match: "7" and preserves snapshot on 304
        $snapAfter304 = $flags->snapshot(forceRefresh: true);
        $this->assertSame('7', $snapAfter304['revision'] ?? null);
        $this->assertSame('"7"', $history[1]['request']->getHeaderLine('If-None-Match'));

        // 3. Platform 503 outage serves stale snapshot (staleIfError)
        $snapAfter503 = $flags->snapshot(forceRefresh: true);
        $this->assertSame('7', $snapAfter503['revision'] ?? null);
        $this->assertTrue($flags->enabled('yard.bay-allocation', EvalContext::forClient('acme')));

        // 4. Sync sends declared definitions
        $syncRes = $flags->sync();
        $this->assertSame(1, $syncRes['created']);

        // 5. Pennant driver evaluates & forwards set(false) with X-On-Behalf-Of
        $pennant = new FlowCatalystPennantDriver($flags);
        $this->assertTrue($pennant->get('yard.bay-allocation', 'acme'));
        $this->assertSame(['yard.bay-allocation'], $pennant->defined());
        $pennant->set(
            'yard.bay-allocation',
            EvalContext::forClient('clt_0ACME')->withPrincipal('usr_42'),
            false,
        );
        $putReq = $history[4]['request'];
        $this->assertSame('PUT', $putReq->getMethod());
        $this->assertSame('usr_42', $putReq->getHeaderLine('X-On-Behalf-Of'));
        $this->assertSame('{"value":false}', (string) $putReq->getBody());
    }
}
