<?php

declare(strict_types=1);

namespace FlowCatalyst\Tests\Unit\Auth\Support;

use FlowCatalyst\Auth\Support\JwksCache;
use FlowCatalyst\Auth\Support\JwtSignature;
use GuzzleHttp\Client;
use GuzzleHttp\Handler\MockHandler;
use GuzzleHttp\HandlerStack;
use GuzzleHttp\Psr7\Response;
use Illuminate\Cache\ArrayStore;
use Illuminate\Cache\Repository;
use PHPUnit\Framework\TestCase;

/**
 * EdDSA (Ed25519, RFC 8037) verification via ext-sodium, with strict
 * alg <-> key-type binding.
 */
final class JwtSignatureEdDsaTest extends TestCase
{
    private const BASE = 'https://fc.test';

    private string $edSecret;
    private string $edPublic;
    private \OpenSSLAsymmetricKey $rsa;
    /** @var array<string, mixed> */
    private array $rsaJwk;

    protected function setUp(): void
    {
        if (!function_exists('sodium_crypto_sign_keypair')) {
            $this->markTestSkipped('ext-sodium not available');
        }
        $kp = sodium_crypto_sign_keypair();
        $this->edSecret = sodium_crypto_sign_secretkey($kp);
        $this->edPublic = sodium_crypto_sign_publickey($kp);

        $this->rsa = openssl_pkey_new(['private_key_bits' => 2048, 'private_key_type' => OPENSSL_KEYTYPE_RSA]);
        $d = openssl_pkey_get_details($this->rsa);
        $this->rsaJwk = ['kty' => 'RSA', 'kid' => 'rsa-1', 'alg' => 'RS256', 'use' => 'sig',
            'n' => JwtSignature::b64uEncode($d['rsa']['n']), 'e' => JwtSignature::b64uEncode($d['rsa']['e'])];
    }

    /** @return array<string, mixed> */
    private function okpJwk(string $kid = 'ed-1', ?string $x = null): array
    {
        return ['kty' => 'OKP', 'crv' => 'Ed25519', 'x' => JwtSignature::b64uEncode($x ?? $this->edPublic),
            'alg' => 'EdDSA', 'use' => 'sig', 'kid' => $kid];
    }

    /** @param list<array<string, mixed>> $keys */
    private function jwks(array $keys): JwksCache
    {
        $disc = json_encode(['issuer' => self::BASE, 'jwks_uri' => self::BASE . '/jwks']);
        $set = json_encode(['keys' => $keys]);
        // Generous queue: the forced refetch on an unknown kid may re-read both documents.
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

    private function edToken(string $alg = 'EdDSA', ?string $kid = 'ed-1', bool $tamper = false): string
    {
        $hdr = ['alg' => $alg, 'typ' => 'JWT'];
        if ($kid !== null) {
            $hdr['kid'] = $kid;
        }
        $h = JwtSignature::b64uEncode(json_encode($hdr));
        $p = JwtSignature::b64uEncode(json_encode(['sub' => 'u']));
        $sig = sodium_crypto_sign_detached("$h.$p", $this->edSecret);
        if ($tamper) {
            $sig[0] = $sig[0] ^ "\x01";
        }
        return "$h.$p." . JwtSignature::b64uEncode($sig);
    }

    private function rsaToken(string $kid): string
    {
        $h = JwtSignature::b64uEncode(json_encode(['alg' => 'RS256', 'kid' => $kid]));
        $p = JwtSignature::b64uEncode(json_encode(['sub' => 'u']));
        openssl_sign("$h.$p", $sig, $this->rsa, OPENSSL_ALGO_SHA256);
        return "$h.$p." . JwtSignature::b64uEncode($sig);
    }

    private function verify(string $jwt, JwksCache $jwks, bool $eddsa = true): ?array
    {
        return $eddsa
            ? JwtSignature::verify($jwt, $jwks, self::BASE, JwtSignature::ALGS_PLATFORM)
            : JwtSignature::verify($jwt, $jwks, self::BASE);
    }

    public function test_valid_eddsa_token_verifies(): void
    {
        $r = $this->verify($this->edToken(), $this->jwks([$this->rsaJwk, $this->okpJwk()]));
        $this->assertNotNull($r);
        $this->assertSame('u', $r['payload']['sub']);
    }

    public function test_ed25519_alg_name_is_accepted(): void
    {
        $this->assertNotNull($this->verify($this->edToken('Ed25519'), $this->jwks([$this->okpJwk()])));
    }

    public function test_token_without_kid_tries_every_ed25519_key(): void
    {
        $other = sodium_crypto_sign_publickey(sodium_crypto_sign_keypair());
        $jwks = $this->jwks([$this->rsaJwk, $this->okpJwk('ed-0', $other), $this->okpJwk('ed-1')]);
        $this->assertNotNull($this->verify($this->edToken('EdDSA', null), $jwks));
    }

    public function test_tampered_signature_fails(): void
    {
        $this->assertNull($this->verify($this->edToken('EdDSA', 'ed-1', true), $this->jwks([$this->okpJwk()])));
    }

    public function test_tampered_payload_fails(): void
    {
        [$h, , $s] = explode('.', $this->edToken());
        $p = JwtSignature::b64uEncode(json_encode(['sub' => 'attacker']));
        $this->assertNull($this->verify("$h.$p.$s", $this->jwks([$this->okpJwk()])));
    }

    public function test_eddsa_token_against_rsa_only_jwks_fails(): void
    {
        $this->assertNull($this->verify($this->edToken(), $this->jwks([$this->rsaJwk])));
        $this->assertNull($this->verify($this->edToken('EdDSA', null), $this->jwks([$this->rsaJwk])));
    }

    public function test_eddsa_token_whose_kid_points_at_rsa_key_fails(): void
    {
        $this->assertNull($this->verify($this->edToken('EdDSA', 'rsa-1'), $this->jwks([$this->rsaJwk, $this->okpJwk()])));
    }

    public function test_rs256_token_whose_kid_points_at_okp_key_fails(): void
    {
        $this->assertNull($this->verify($this->rsaToken('ed-1'), $this->jwks([$this->rsaJwk, $this->okpJwk()])));
    }

    public function test_rs256_still_verifies(): void
    {
        $jwks = $this->jwks([$this->rsaJwk, $this->okpJwk()]);
        $this->assertNotNull($this->verify($this->rsaToken('rsa-1'), $jwks));
    }

    public function test_eddsa_is_refused_unless_the_caller_allows_it(): void
    {
        // Default allow-list is RS256 only (the field-token contract).
        $this->assertNull($this->verify($this->edToken(), $this->jwks([$this->okpJwk()]), false));
    }

    public function test_wrong_curve_or_bad_x_length_is_ignored(): void
    {
        $badCrv = $this->okpJwk();
        $badCrv['crv'] = 'Ed448';
        $this->assertNull($this->verify($this->edToken(), $this->jwks([$badCrv])));
        $this->assertNull($this->verify($this->edToken(), $this->jwks([$this->okpJwk('ed-1', substr($this->edPublic, 0, 31))])));
    }

    public function test_signature_must_be_64_bytes(): void
    {
        [$h, $p] = explode('.', $this->edToken());
        $short = JwtSignature::b64uEncode(str_repeat('a', 63));
        $this->assertNull($this->verify("$h.$p.$short", $this->jwks([$this->okpJwk()])));
    }

    /** @return array<string, array{0: string}> */
    public static function refusedAlgs(): array
    {
        return ['none' => ['none'], 'HS256' => ['HS256'], 'ES256' => ['ES256'], 'PS256' => ['PS256'], 'ML-DSA-65' => ['ML-DSA-65']];
    }

    #[\PHPUnit\Framework\Attributes\DataProvider("refusedAlgs")]
    public function test_other_algs_are_refused(string $alg): void
    {
        $h = JwtSignature::b64uEncode(json_encode(['alg' => $alg, 'kid' => 'ed-1']));
        $p = JwtSignature::b64uEncode(json_encode(['sub' => 'u']));
        $jwt = "$h.$p." . JwtSignature::b64uEncode(str_repeat('s', 64));
        $this->assertNull($this->verify($jwt, $this->jwks([$this->rsaJwk, $this->okpJwk()])));
    }

    public function test_ml_dsa_refusal_names_the_remedy(): void
    {
        $logged = [];
        $logger = new class ($logged) {
            /** @param list<string> $sink */
            public function __construct(public array &$sink) {}
            public function warning(string $m): void { $this->sink[] = $m; }
        };
        $app = new \Illuminate\Container\Container();
        $app->instance('log', $logger);
        \Illuminate\Support\Facades\Facade::setFacadeApplication($app);
        try {
            $h = JwtSignature::b64uEncode(json_encode(['alg' => 'ML-DSA-65', 'kid' => 'k']));
            $p = JwtSignature::b64uEncode(json_encode(['sub' => 'u']));
            $this->assertNull($this->verify("$h.$p." . JwtSignature::b64uEncode('x'), $this->jwks([])));
        } finally {
            \Illuminate\Support\Facades\Facade::clearResolvedInstances();
            \Illuminate\Support\Facades\Facade::setFacadeApplication(null);
        }
        $this->assertCount(1, $logged);
        $this->assertStringContainsString('this SDK does not verify ML-DSA tokens', $logged[0]);
        $this->assertStringContainsString('RS256 or EdDSA', $logged[0]);
    }
}
