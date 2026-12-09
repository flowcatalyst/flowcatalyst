<?php

declare(strict_types=1);

namespace FlowCatalyst\Tests\Unit\FileSign;

use FlowCatalyst\FileSign\FileSignException;
use FlowCatalyst\FileSign\FileSignVerifier;
use PHPUnit\Framework\TestCase;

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
}
