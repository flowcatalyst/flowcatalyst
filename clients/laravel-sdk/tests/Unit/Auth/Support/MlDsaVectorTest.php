<?php

declare(strict_types=1);

namespace FlowCatalyst\Tests\Unit\Auth\Support;

use FlowCatalyst\Auth\Support\AccessTokenValidator;
use FlowCatalyst\Auth\Support\JwksCache;
use FlowCatalyst\Auth\Support\JwtSignature;
use GuzzleHttp\Client;
use GuzzleHttp\Handler\MockHandler;
use GuzzleHttp\HandlerStack;
use GuzzleHttp\Psr7\Response;
use Illuminate\Cache\ArrayStore;
use Illuminate\Cache\Repository;
use Illuminate\Container\Container;
use Illuminate\Support\Facades\Facade;
use PHPUnit\Framework\Attributes\DataProvider;
use PHPUnit\Framework\TestCase;

/**
 * The shared ML-DSA-65 / RS256 access-token vector
 * (clients/rust-sdk/tests/fixtures/wire/mldsa-token.json, read by every SDK).
 *
 * RS256 always verifies. ML-DSA-65 verifies only where this PHP's OpenSSL can
 * (JwtSignature::mlDsaSupported(): PHP 8.4+ with OpenSSL ML-DSA); everywhere
 * else the valid ML-DSA token is refused with a logged reason naming what is
 * missing, and every other ML-DSA case is refused too. Nothing is ever
 * accepted unverified.
 */
final class MlDsaVectorTest extends TestCase
{
    private const BASE = 'https://fc.test';

    /** @return array<string, mixed> */
    private static function vector(): array
    {
        $raw = file_get_contents(__DIR__ . '/../../../../../rust-sdk/tests/fixtures/wire/mldsa-token.json');
        self::assertNotFalse($raw);
        return json_decode($raw, true, 512, JSON_THROW_ON_ERROR);
    }

    /** @return array<string, array{0: string, 1: string, 2: string}> */
    public static function cases(): array
    {
        $out = [];
        foreach (self::vector()['cases'] as $c) {
            $out[$c['name']] = [$c['name'], $c['token'], $c['expect']];
        }
        return $out;
    }

    /** @param list<array<string, mixed>>|null $keys */
    private function jwks(?array $keys = null): JwksCache
    {
        $v = self::vector();
        $disc = json_encode(['issuer' => $v['issuer'], 'jwks_uri' => self::BASE . '/jwks']);
        $set = json_encode(['keys' => $keys ?? $v['jwks']['keys']]);
        $responses = [];
        for ($i = 0; $i < 6; $i++) {
            $responses[] = new Response(200, [], $disc);
            $responses[] = new Response(200, [], $set);
        }
        return new JwksCache(
            new Client(['handler' => HandlerStack::create(new MockHandler($responses))]),
            new Repository(new ArrayStore()),
        );
    }

    private function validator(?JwksCache $jwks = null): AccessTokenValidator
    {
        $v = self::vector();
        $now = strtotime($v['now']);
        return new AccessTokenValidator($jwks ?? $this->jwks(), self::BASE, $v['issuer'], false, fn (): int => $now);
    }

    /** @return list<string> the warnings logged while $fn runs */
    private function captureLog(callable $fn): array
    {
        $logged = [];
        $logger = new class ($logged) {
            /** @param list<string> $sink */
            public function __construct(public array &$sink) {}
            public function warning(string $m): void { $this->sink[] = $m; }
        };
        $app = new Container();
        $app->instance('log', $logger);
        Facade::setFacadeApplication($app);
        try {
            $fn();
        } finally {
            Facade::clearResolvedInstances();
            Facade::setFacadeApplication(null);
        }
        return $logged;
    }

    #[DataProvider('cases')]
    public function test_vector_case(string $name, string $token, string $expect): void
    {
        $user = $this->validator()->validate($token);
        $shouldAccept = $expect === 'valid' && ($name !== 'valid_ml_dsa_65' || JwtSignature::mlDsaSupported());
        if ($shouldAccept) {
            $this->assertNotNull($user, "$name must verify");
            $this->assertSame("prn_VECTOR1", $user->sub);
        } else {
            $this->assertNull($user, "$name must be refused");
        }
    }

    public function test_valid_rs256_always_verifies(): void
    {
        $c = self::cases()['valid_rs256'];
        $this->assertNotNull($this->validator()->validate($c[1]));
    }

    public function test_ml_dsa_verifies_or_refuses_with_the_missing_capability_named(): void
    {
        $token = self::cases()['valid_ml_dsa_65'][1];
        $result = null;
        $logged = $this->captureLog(function () use ($token, &$result): void {
            $result = $this->validator()->validate($token);
        });
        if (JwtSignature::mlDsaSupported()) {
            $this->assertNotNull($result);
            $this->assertSame([], $logged);
        } else {
            $this->assertNull($result);
            $this->assertCount(1, $logged);
            $this->assertStringContainsString('ML-DSA-65 token cannot be verified', $logged[0]);
            $this->assertStringContainsString('OpenSSL', $logged[0]);
            $this->assertStringContainsString('RS256', $logged[0]);
        }
    }

    /** Key-shape strictness applies (and is tested) on every runtime that can verify. */
    public function test_akp_key_strictness(): void
    {
        if (!JwtSignature::mlDsaSupported()) {
            $this->markTestSkipped('this PHP/OpenSSL cannot verify ML-DSA-65');
        }
        $token = self::cases()['valid_ml_dsa_65'][1];
        $keys = self::vector()['jwks']['keys'];
        $i = array_key_last(array_filter($keys, fn ($k) => $k['kty'] === 'AKP'));

        $mutations = [
            'no alg' => fn (array $k) => array_diff_key($k, ['alg' => 1]),
            'other alg' => fn (array $k) => ['alg' => 'ML-DSA-87'] + $k,
            'priv present' => fn (array $k) => $k + ['priv' => $k['pub']],
            'pub too short' => fn (array $k) => ['pub' => JwtSignature::b64uEncode(substr(JwtSignature::b64uDecode($k['pub']), 0, 1951))] + $k,
            'pub too long' => fn (array $k) => ['pub' => JwtSignature::b64uEncode(JwtSignature::b64uDecode($k['pub']) . "\0")] + $k,
            'wrong kty' => fn (array $k) => ['kty' => 'OKP'] + $k,
        ];
        foreach ($mutations as $label => $mutate) {
            $set = $keys;
            $set[$i] = $mutate($keys[$i]);
            $this->assertNull($this->validator($this->jwks($set))->validate($token), $label);
        }
        // Unmutated control.
        $this->assertNotNull($this->validator($this->jwks($keys))->validate($token));
    }

    public function test_ml_dsa_signature_must_be_exactly_3309_bytes(): void
    {
        // The 3308/3310-byte vector cases are refused by the length check
        // before OpenSSL is consulted, on every runtime.
        foreach (['ml_dsa_65_signature_of_3308_bytes', 'ml_dsa_65_signature_of_3310_bytes'] as $name) {
            $parts = explode('.', self::cases()[$name][1]);
            $this->assertNotSame(3309, strlen(JwtSignature::b64uDecode($parts[2])));
            $this->assertNull($this->validator()->validate(self::cases()[$name][1]), $name);
        }
    }

    public function test_probe_matches_what_openssl_can_do(): void
    {
        $this->assertSame(
            JwtSignature::mlDsaSupported(),
            $this->validator()->validate(self::cases()['valid_ml_dsa_65'][1]) !== null,
        );
    }

    /** Simulates a PHP/OpenSSL without ML-DSA (the probe answers false): refused and explained, never accepted. */
    public function test_runtime_without_ml_dsa_fails_closed(): void
    {
        $prop = new \ReflectionProperty(JwtSignature::class, 'mlDsaSupported');
        $before = $prop->getValue();
        $prop->setValue(null, false);
        try {
            $token = self::cases()['valid_ml_dsa_65'][1];
            $result = 'unset';
            $logged = $this->captureLog(function () use ($token, &$result): void {
                $result = $this->validator()->validate($token);
            });
            $this->assertNull($result);
            $this->assertCount(1, $logged);
            $this->assertStringContainsString('ML-DSA-65 token cannot be verified', $logged[0]);
            $this->assertStringContainsString('needs PHP 8.4+ built against OpenSSL 3.5+', $logged[0]);
            // RS256 is unaffected.
            $this->assertNotNull($this->validator()->validate(self::cases()['valid_rs256'][1]));
        } finally {
            $prop->setValue(null, $before);
        }
    }
}
