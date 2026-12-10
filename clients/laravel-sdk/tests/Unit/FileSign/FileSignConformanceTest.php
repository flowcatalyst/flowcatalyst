<?php

declare(strict_types=1);

namespace FlowCatalyst\Tests\Unit\FileSign;

use FlowCatalyst\FileSign\FileSignException;
use FlowCatalyst\FileSign\FileSignVerifier;
use PHPUnit\Framework\TestCase;
use ReflectionProperty;
use SplFileInfo;
use ZipArchive;

final class FileSignConformanceTest extends TestCase
{
    public function testFcSigV1Vectors(): void
    {
        $raw = file_get_contents(__DIR__ . '/../../Fixtures/filesign/fcsig-v1.json');
        self::assertIsString($raw);
        $v = json_decode($raw, true, 512, JSON_THROW_ON_ERROR);
        $verifier = FileSignVerifier::fromJwks($v['jwks']);

        foreach ($v['cases'] as $c) {
            $envBytes = json_encode($c['envelope'], JSON_THROW_ON_ERROR);
            $files = [];
            foreach ($c['files'] as $p => $b64) {
                $files[$p] = base64_decode($b64, true);
            }
            $got = 'valid';
            $hybrid = false;
            try {
                $vm = $verifier->verifyFiles(
                    $envBytes,
                    static fn (string $p): string => $files[$p] ?? throw new FileSignException(FileSignException::REASON_FILE_MISSING, $p),
                    [
                        'policy' => $c['policy'] ?? 'classical',
                        'expectedIssuer' => $c['expectedIssuer'] ?? null,
                        'expectedClientId' => $c['expectedClientId'] ?? null,
                        'expectedPurpose' => $c['expectedPurpose'] ?? null,
                    ],
                );
                $hybrid = $vm['hybrid'];
            } catch (FileSignException $e) {
                $got = $e->reason();
            }
            self::assertSame($c['expect'], $got, $c['name']);
            if ($got === 'valid') {
                self::assertSame((bool) ($c['expectHybrid'] ?? false), $hybrid, $c['name'] . ' hybrid');
            }
        }
    }

    public function testZipV1Vectors(): void
    {
        $raw = file_get_contents(__DIR__ . '/../../Fixtures/filesign/zip-v1.json');
        self::assertIsString($raw);
        $v = json_decode($raw, true, 512, JSON_THROW_ON_ERROR);
        $verifier = FileSignVerifier::fromJwks($v['jwks']);

        foreach ($v['cases'] as $c) {
            $tmp = tempnam(sys_get_temp_dir(), 'fcsig_');
            self::assertIsString($tmp);
            file_put_contents($tmp, base64_decode($c['zipBase64'], true));
            try {
                $got = 'valid';
                $hybrid = false;
                try {
                    $vm = $verifier->verifySignedZip($tmp, [
                        'policy' => $c['policy'] ?? 'classical',
                        'expectedClientId' => $c['expectedClientId'] ?? null,
                        'expectedPurpose' => $c['expectedPurpose'] ?? null,
                    ]);
                    $hybrid = $vm['hybrid'];
                } catch (FileSignException $e) {
                    $got = $e->reason();
                }
                self::assertSame($c['expect'], $got, $c['name']);
                if ($got === 'valid') {
                    self::assertSame((bool) ($c['expectHybrid'] ?? false), $hybrid, $c['name'] . ' hybrid');
                }
            } finally {
                @unlink($tmp);
            }
        }
    }

    public function testSkipsUnsupportedMlDsaKeyUnderClassicalPolicyAndFailsClosedForHybridPq(): void
    {
        $raw = file_get_contents(__DIR__ . '/../../Fixtures/filesign/fcsig-v1.json');
        self::assertIsString($raw);
        $v = json_decode($raw, true, 512, JSON_THROW_ON_ERROR);

        $prop = new ReflectionProperty(FileSignVerifier::class, 'mlDsaKeyLoader');
        $prop->setValue(null, static fn (string $pem): false => false);
        try {
            $verifier = FileSignVerifier::fromJwks($v['jwks']);

            $hybridCase = null;
            foreach ($v['cases'] as $c) {
                if ($c['expect'] === 'valid' && !empty($c['expectHybrid'])) {
                    $hybridCase = $c;
                    break;
                }
            }
            self::assertNotNull($hybridCase);
            $envBytes = json_encode($hybridCase['envelope'], JSON_THROW_ON_ERROR);

            // Classical succeeds despite ML-DSA-65 being unsupported.
            $vm = $verifier->verifyEnvelope($envBytes, ['policy' => 'classical']);
            self::assertFalse($vm['hybrid']);

            // Hybrid and PQ fail closed.
            foreach (['hybrid', 'pq'] as $policy) {
                try {
                    $verifier->verifyEnvelope($envBytes, ['policy' => $policy]);
                    self::fail("Expected policy_not_met for policy={$policy}");
                } catch (FileSignException $e) {
                    self::assertSame(FileSignException::REASON_POLICY_NOT_MET, $e->reason());
                }
            }

            // Malformed ML-DSA-65 pub length still throws malformed.
            try {
                FileSignVerifier::fromJwks([
                    'keys' => [[
                        'kty' => 'AKP',
                        'alg' => 'ML-DSA-65',
                        'kid' => 'bad-pq',
                        'pub' => self::b64url(str_repeat("\x01", 32)),
                    ]],
                ]);
                self::fail('Expected malformed for bad ML-DSA-65 pub length');
            } catch (FileSignException $e) {
                self::assertSame(FileSignException::REASON_MALFORMED, $e->reason());
            }
        } finally {
            $prop->setValue(null, null);
        }
    }

    public function testRejectsWeakRsaKeyAndBadExponent(): void
    {
        // Generate a real 1024-bit RSA key
        $res = openssl_pkey_new([
            'private_key_bits' => 1024,
            'private_key_type' => OPENSSL_KEYTYPE_RSA,
        ]);
        self::assertNotFalse($res);
        $details = openssl_pkey_get_details($res);
        self::assertIsArray($details);
        $n1024 = $details['rsa']['n'];
        $e65537 = $details['rsa']['e'];

        // 1024-bit key rejected
        try {
            FileSignVerifier::fromJwks([
                'keys' => [[
                    'kty' => 'RSA',
                    'alg' => 'RS256',
                    'kid' => 'rsa-1024',
                    'n' => self::b64url($n1024),
                    'e' => self::b64url($e65537),
                ]],
            ]);
            self::fail('Expected malformed for 1024-bit RSA key');
        } catch (FileSignException $e) {
            self::assertSame(FileSignException::REASON_MALFORMED, $e->reason());
        }

        // Leading-zero-padded 1024-bit key (256 raw bytes, only 1024 significant bits) rejected
        $paddedWeakN = str_repeat("\x00", 128) . $n1024;
        self::assertSame(256, strlen($paddedWeakN));
        try {
            FileSignVerifier::fromJwks([
                'keys' => [[
                    'kty' => 'RSA',
                    'alg' => 'RS256',
                    'kid' => 'rsa-padded-weak',
                    'n' => self::b64url($paddedWeakN),
                    'e' => self::b64url($e65537),
                ]],
            ]);
            self::fail('Expected malformed for leading-zero-padded weak RSA key');
        } catch (FileSignException $e) {
            self::assertSame(FileSignException::REASON_MALFORMED, $e->reason());
        }

        // 2048-bit modulus with invalid exponents (e=1, e=2, even e) rejected
        $validN = "\x80" . str_repeat("\x01", 255);
        foreach (["\x01", "\x02", "\x01\x00\x00"] as $badE) {
            try {
                FileSignVerifier::fromJwks([
                    'keys' => [[
                        'kty' => 'RSA',
                        'alg' => 'RS256',
                        'kid' => 'rsa-bad-e',
                        'n' => self::b64url($validN),
                        'e' => self::b64url($badE),
                    ]],
                ]);
                self::fail('Expected malformed for invalid RSA exponent');
            } catch (FileSignException $e) {
                self::assertSame(FileSignException::REASON_MALFORMED, $e->reason());
            }
        }
    }

    public function testRejectsPrivateKeyMembersInJwks(): void
    {
        $kp = sodium_crypto_sign_keypair();
        $pub = sodium_crypto_sign_publickey($kp);

        // OKP with d
        try {
            FileSignVerifier::fromJwks([
                'keys' => [[
                    'kty' => 'OKP',
                    'crv' => 'Ed25519',
                    'alg' => 'EdDSA',
                    'kid' => 'ed-priv',
                    'x' => self::b64url($pub),
                    'd' => self::b64url(str_repeat("\x02", 32)),
                ]],
            ]);
            self::fail('Expected malformed for OKP with d');
        } catch (FileSignException $e) {
            self::assertSame(FileSignException::REASON_MALFORMED, $e->reason());
        }

        // RSA with d
        try {
            FileSignVerifier::fromJwks([
                'keys' => [[
                    'kty' => 'RSA',
                    'alg' => 'RS256',
                    'kid' => 'rsa-priv',
                    'n' => self::b64url("\x80" . str_repeat("\x01", 255)),
                    'e' => self::b64url("\x01\x00\x01"),
                    'd' => self::b64url("\x01"),
                ]],
            ]);
            self::fail('Expected malformed for RSA with d');
        } catch (FileSignException $e) {
            self::assertSame(FileSignException::REASON_MALFORMED, $e->reason());
        }

        // AKP with priv
        try {
            FileSignVerifier::fromJwks([
                'keys' => [[
                    'kty' => 'AKP',
                    'alg' => 'ML-DSA-65',
                    'kid' => 'pq-priv',
                    'pub' => self::b64url(str_repeat("\x01", 1952)),
                    'priv' => self::b64url(str_repeat("\x02", 32)),
                ]],
            ]);
            self::fail('Expected malformed for AKP with priv');
        } catch (FileSignException $e) {
            self::assertSame(FileSignException::REASON_MALFORMED, $e->reason());
        }
    }

    public function testRejectsDuplicateKidInJwks(): void
    {
        $kp1 = sodium_crypto_sign_keypair();
        $kp2 = sodium_crypto_sign_keypair();
        try {
            FileSignVerifier::fromJwks([
                'keys' => [
                    [
                        'kty' => 'OKP',
                        'crv' => 'Ed25519',
                        'alg' => 'EdDSA',
                        'kid' => 'dup-kid',
                        'x' => self::b64url(sodium_crypto_sign_publickey($kp1)),
                    ],
                    [
                        'kty' => 'OKP',
                        'crv' => 'Ed25519',
                        'alg' => 'EdDSA',
                        'kid' => 'dup-kid',
                        'x' => self::b64url(sodium_crypto_sign_publickey($kp2)),
                    ],
                ],
            ]);
            self::fail('Expected malformed for duplicate kid in JWKS');
        } catch (FileSignException $e) {
            self::assertSame(FileSignException::REASON_MALFORMED, $e->reason());
        }
    }

    public function testRejectsDuplicateKidAndTooManySignaturesInEnvelope(): void
    {
        [$verifier, $env] = $this->makeSignedEnvelope('hello', '2026-04-01T12:00:00Z');

        // Duplicate kid
        $dupEnv = $env;
        $dupEnv['signatures'] = [$env['signatures'][0], $env['signatures'][0]];
        try {
            $verifier->verifyEnvelope(json_encode($dupEnv, JSON_THROW_ON_ERROR));
            self::fail('Expected malformed for duplicate kid in envelope');
        } catch (FileSignException $e) {
            self::assertSame(FileSignException::REASON_MALFORMED, $e->reason());
        }

        // > 16 signatures
        $many = [$env['signatures'][0]];
        for ($i = 1; $i <= FileSignVerifier::MAX_SIGNATURES; $i++) {
            $many[] = [
                'alg' => 'EdDSA',
                'kid' => "extra-kid-{$i}",
                'sig' => $env['signatures'][0]['sig'],
            ];
        }
        $tooManyEnv = $env;
        $tooManyEnv['signatures'] = $many;
        try {
            $verifier->verifyEnvelope(json_encode($tooManyEnv, JSON_THROW_ON_ERROR));
            self::fail('Expected malformed for > 16 signatures');
        } catch (FileSignException $e) {
            self::assertSame(FileSignException::REASON_MALFORMED, $e->reason());
        }
    }

    public function testValidatesIssuedAtAsRfc3339(): void
    {
        foreach (['not-a-date', '2026-04-01', '2026-02-29T00:00:00Z', '2026-13-01T00:00:00Z', '2026-04-01T12:00:00'] as $bad) {
            [$verifier, $env] = $this->makeSignedEnvelope('hello', $bad);
            try {
                $verifier->verifyEnvelope(json_encode($env, JSON_THROW_ON_ERROR));
                self::fail("Expected malformed for issuedAt={$bad}");
            } catch (FileSignException $e) {
                self::assertSame(FileSignException::REASON_MALFORMED, $e->reason(), "issuedAt={$bad}");
            }
        }

        [$verifier, $env] = $this->makeSignedEnvelope('hello', '2026-04-01T12:34:56.789+02:00');
        $vm = $verifier->verifyEnvelope(json_encode($env, JSON_THROW_ON_ERROR));
        self::assertSame('2026-04-01T12:34:56.789+02:00', $vm['payload']['issuedAt']);
    }

    public function testRejectsZipBombManifestAndOversizedPayloadEntryAndStreamsVerifyFiles(): void
    {
        $content = 'small-data';
        [$verifier, $env] = $this->makeSignedEnvelope($content, '2026-04-01T12:00:00Z');
        $envJson = json_encode($env, JSON_THROW_ON_ERROR);

        // 1. Oversized manifest entry (> MAX_ENVELOPE_BYTES)
        $tmp1 = tempnam(sys_get_temp_dir(), 'fcsig_bomb_manifest_');
        self::assertIsString($tmp1);
        try {
            $zip = new ZipArchive();
            self::assertTrue($zip->open($tmp1, ZipArchive::CREATE | ZipArchive::OVERWRITE));
            $zip->addFromString(FileSignVerifier::ZIP_MANIFEST_PATH, str_repeat('A', FileSignVerifier::MAX_ENVELOPE_BYTES + 1024));
            $zip->addFromString('data.txt', $content);
            $zip->close();

            try {
                $verifier->verifySignedZip($tmp1);
                self::fail('Expected envelope_too_large for oversized zip manifest');
            } catch (FileSignException $e) {
                self::assertSame(FileSignException::REASON_ENVELOPE_TOO_LARGE, $e->reason());
            }
        } finally {
            @unlink($tmp1);
        }

        // 2. Oversized / zip-bomb payload entry (2 MiB of zeroes when manifest expects 10 bytes)
        $tmp2 = tempnam(sys_get_temp_dir(), 'fcsig_bomb_entry_');
        self::assertIsString($tmp2);
        try {
            $zip = new ZipArchive();
            self::assertTrue($zip->open($tmp2, ZipArchive::CREATE | ZipArchive::OVERWRITE));
            $zip->addFromString(FileSignVerifier::ZIP_MANIFEST_PATH, $envJson);
            $zip->addFromString('data.txt', str_repeat("\x00", 2 * 1024 * 1024));
            $zip->close();

            try {
                $verifier->verifySignedZip($tmp2);
                self::fail('Expected size_mismatch for zip-bomb payload entry');
            } catch (FileSignException $e) {
                self::assertSame(FileSignException::REASON_SIZE_MISMATCH, $e->reason());
            }
        } finally {
            @unlink($tmp2);
        }

        // 3. Streaming verifyFiles with stream resource, SplFileInfo, and verifyFilePaths
        $tmpFile = tempnam(sys_get_temp_dir(), 'fcsig_stream_');
        self::assertIsString($tmpFile);
        file_put_contents($tmpFile, $content);
        try {
            $vm1 = $verifier->verifyFiles($envJson, static function () use ($tmpFile) {
                $fh = fopen($tmpFile, 'rb');
                self::assertIsResource($fh);
                return $fh;
            });
            self::assertSame('https://test.issuer', $vm1['payload']['issuer']);

            $vm2 = $verifier->verifyFiles($envJson, static fn (): SplFileInfo => new SplFileInfo($tmpFile));
            self::assertSame('https://test.issuer', $vm2['payload']['issuer']);

            $vm3 = $verifier->verifyFilePaths($envJson, ['data.txt' => $tmpFile]);
            self::assertSame('https://test.issuer', $vm3['payload']['issuer']);
        } finally {
            @unlink($tmpFile);
        }
    }

    /**
     * @return array{0: FileSignVerifier, 1: array<string, mixed>}
     */
    private function makeSignedEnvelope(string $content, string $issuedAt): array
    {
        $kp = sodium_crypto_sign_keypair();
        $pub = sodium_crypto_sign_publickey($kp);
        $sec = sodium_crypto_sign_secretkey($kp);
        $kid = 'test-ed-1';

        $verifier = FileSignVerifier::fromJwks([
            'keys' => [[
                'kty' => 'OKP',
                'crv' => 'Ed25519',
                'alg' => 'EdDSA',
                'kid' => $kid,
                'x' => self::b64url($pub),
            ]],
        ]);

        $payload = [
            'version' => FileSignVerifier::VERSION,
            'issuer' => 'https://test.issuer',
            'issuedAt' => $issuedAt,
            'files' => [[
                'path' => 'data.txt',
                'sha256' => self::b64url(hash('sha256', $content, true)),
                'sha512' => self::b64url(hash('sha512', $content, true)),
                'sizeBytes' => strlen($content),
            ]],
        ];
        $payloadBytes = json_encode($payload, JSON_THROW_ON_ERROR);
        $sig = sodium_crypto_sign_detached("fc-file-sig/v1\x00" . $payloadBytes, $sec);

        $env = [
            'version' => FileSignVerifier::VERSION,
            'payloadCanonical' => self::b64url($payloadBytes),
            'signatures' => [[
                'alg' => 'EdDSA',
                'kid' => $kid,
                'sig' => self::b64url($sig),
            ]],
        ];

        return [$verifier, $env];
    }

    private static function b64url(string $bytes): string
    {
        return rtrim(strtr(base64_encode($bytes), '+/', '-_'), '=');
    }
}
