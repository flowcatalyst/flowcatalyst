<?php

declare(strict_types=1);

namespace FlowCatalyst\FileSign;

use ZipArchive;

/**
 * Standalone fc-file-sig/v1 verifier for PHP / Laravel (single-file, multi-file, and signed ZIP
 * bundles) supporting EdDSA (ext-sodium), RS256, and opt-in ML-DSA-65 hybrid (PHP 8.4+ OpenSSL).
 */
final class FileSignVerifier
{
    public const VERSION = 'fc-file-sig/v1';
    public const ZIP_MANIFEST_PATH = 'META-INF/signature.fcsig.json';
    public const MAX_ENVELOPE_BYTES = 262144;

    private const DOMAIN_PREFIX = "fc-file-sig/v1\x00";
    private const ML_DSA_65_PUB_BYTES = 1952;
    private const ML_DSA_65_SIG_BYTES = 3309;
    private const ML_DSA_65_SPKI_PREFIX = '308207b2300b0609608648016503040312038207a100';

    /** @var array<string, array{alg: string, key: mixed}> */
    private array $keys = [];

    /**
     * @param array<string, mixed>|string $jwks
     */
    public static function fromJwks(array|string $jwks): self
    {
        $doc = is_string($jwks) ? json_decode($jwks, true) : $jwks;
        if (!is_array($doc) || !isset($doc['keys']) || !is_array($doc['keys'])) {
            throw new FileSignException(FileSignException::REASON_MALFORMED, 'JWKS missing keys array');
        }
        $self = new self();
        foreach ($doc['keys'] as $jwk) {
            if (!is_array($jwk)) {
                continue;
            }
            $parsed = self::parseJwk($jwk);
            if ($parsed !== null) {
                $self->keys[$parsed['kid']] = ['alg' => $parsed['alg'], 'key' => $parsed['key']];
            }
        }
        return $self;
    }

    /**
     * @param array{policy?: string, expectedIssuer?: ?string, expectedClientId?: ?string, expectedPurpose?: ?string, strictAllSignatures?: bool} $options
     * @return array{payload: array<string, mixed>, signatures: list<array{alg: string, kid: string}>, hybrid: bool}
     */
    public function verifyEnvelope(string $envelopeBytes, array $options = []): array
    {
        if ($envelopeBytes === '') {
            throw new FileSignException(FileSignException::REASON_MALFORMED, 'empty envelope');
        }
        if (strlen($envelopeBytes) > self::MAX_ENVELOPE_BYTES) {
            throw new FileSignException(FileSignException::REASON_ENVELOPE_TOO_LARGE, 'envelope exceeds limit');
        }
        $policy = $options['policy'] ?? 'classical';
        if (!in_array($policy, ['classical', 'hybrid', 'pq'], true)) {
            throw new FileSignException(FileSignException::REASON_MALFORMED, "unknown policy: {$policy}");
        }

        $env = json_decode($envelopeBytes, true);
        if (!is_array($env)) {
            throw new FileSignException(FileSignException::REASON_MALFORMED, 'invalid envelope JSON');
        }
        if (($env['version'] ?? '') !== self::VERSION) {
            throw new FileSignException(FileSignException::REASON_UNSUPPORTED_VERSION, 'unsupported version');
        }
        $payloadCanonical = $env['payloadCanonical'] ?? '';
        $signatures = $env['signatures'] ?? null;
        if (!is_string($payloadCanonical) || $payloadCanonical === '' || !is_array($signatures) || $signatures === []) {
            throw new FileSignException(FileSignException::REASON_MALFORMED, 'missing payloadCanonical or signatures');
        }

        $payloadBytes = self::decodeB64Url($payloadCanonical);
        $signingInput = self::DOMAIN_PREFIX . $payloadBytes;

        $verified = [];
        $hasClassical = false;
        $hasPQ = false;
        $strictAll = (bool) ($options['strictAllSignatures'] ?? false);

        foreach ($signatures as $entry) {
            if (!is_array($entry)) {
                throw new FileSignException(FileSignException::REASON_MALFORMED, 'invalid signature entry');
            }
            $alg = (string) ($entry['alg'] ?? '');
            $kid = (string) ($entry['kid'] ?? '');
            $sigStr = (string) ($entry['sig'] ?? '');

            if (!in_array($alg, ['EdDSA', 'RS256', 'ML-DSA-65'], true)) {
                throw new FileSignException(FileSignException::REASON_UNSUPPORTED_ALG, "unsupported alg: {$alg}");
            }
            if (!preg_match('/^[A-Za-z0-9._-]{1,64}$/', $kid)) {
                throw new FileSignException(FileSignException::REASON_MALFORMED, "invalid kid: {$kid}");
            }
            $sigBytes = self::decodeB64Url($sigStr);
            if ($alg === 'ML-DSA-65' && strlen($sigBytes) !== self::ML_DSA_65_SIG_BYTES) {
                throw new FileSignException(FileSignException::REASON_INVALID_SIGNATURE, 'invalid ML-DSA-65 signature length');
            }
            if (!isset($this->keys[$kid])) {
                if ($strictAll) {
                    throw new FileSignException(FileSignException::REASON_UNKNOWN_KEY, "unknown kid: {$kid}");
                }
                continue;
            }
            $pub = $this->keys[$kid];
            if ($pub['alg'] !== $alg) {
                throw new FileSignException(FileSignException::REASON_KEY_ALG_MISMATCH, "key alg mismatch for {$kid}");
            }
            if (!self::verifyKeySignature($alg, $pub['key'], $signingInput, $sigBytes)) {
                throw new FileSignException(FileSignException::REASON_INVALID_SIGNATURE, "signature failed for {$alg}/{$kid}");
            }
            $verified[] = ['alg' => $alg, 'kid' => $kid];
            if ($alg === 'EdDSA' || $alg === 'RS256') {
                $hasClassical = true;
            }
            if ($alg === 'ML-DSA-65') {
                $hasPQ = true;
            }
        }

        if ($verified === []) {
            throw new FileSignException(FileSignException::REASON_UNKNOWN_KEY, 'no signature matched a known key');
        }
        if ($policy === 'classical' && !$hasClassical) {
            throw new FileSignException(FileSignException::REASON_POLICY_NOT_MET, 'classical policy not met');
        }
        if ($policy === 'hybrid' && (!$hasClassical || !$hasPQ)) {
            throw new FileSignException(FileSignException::REASON_POLICY_NOT_MET, 'hybrid policy requires classical + ML-DSA-65');
        }
        if ($policy === 'pq' && !$hasPQ) {
            throw new FileSignException(FileSignException::REASON_POLICY_NOT_MET, 'pq policy requires ML-DSA-65');
        }

        $payload = json_decode($payloadBytes, true);
        if (!is_array($payload) || ($payload['version'] ?? '') !== self::VERSION) {
            throw new FileSignException(FileSignException::REASON_MALFORMED, 'invalid payload JSON');
        }
        if (empty($payload['issuer']) || empty($payload['issuedAt']) || empty($payload['files']) || !is_array($payload['files'])) {
            throw new FileSignException(FileSignException::REASON_MALFORMED, 'payload missing required fields');
        }

        $seen = [];
        foreach ($payload['files'] as $f) {
            if (!is_array($f)) {
                throw new FileSignException(FileSignException::REASON_MALFORMED, 'invalid file digest entry');
            }
            $path = (string) ($f['path'] ?? '');
            self::validatePath($path);
            if (isset($seen[$path])) {
                throw new FileSignException(FileSignException::REASON_MALFORMED, "duplicate path: {$path}");
            }
            $seen[$path] = true;
            if (!isset($f['sizeBytes']) || !is_int($f['sizeBytes']) || $f['sizeBytes'] < 0) {
                throw new FileSignException(FileSignException::REASON_MALFORMED, "invalid sizeBytes for {$path}");
            }
            if (strlen(self::decodeB64Url((string) ($f['sha256'] ?? ''))) !== 32
                || strlen(self::decodeB64Url((string) ($f['sha512'] ?? ''))) !== 64) {
                throw new FileSignException(FileSignException::REASON_MALFORMED, "invalid digest length for {$path}");
            }
        }

        if (!empty($options['expectedIssuer']) && $payload['issuer'] !== $options['expectedIssuer']) {
            throw new FileSignException(FileSignException::REASON_ISSUER_MISMATCH, 'issuer mismatch');
        }
        if (!empty($options['expectedClientId']) && ($payload['clientId'] ?? null) !== $options['expectedClientId']) {
            throw new FileSignException(FileSignException::REASON_CLIENT_MISMATCH, 'clientId mismatch');
        }
        if (!empty($options['expectedPurpose']) && ($payload['purpose'] ?? null) !== $options['expectedPurpose']) {
            throw new FileSignException(FileSignException::REASON_PURPOSE_MISMATCH, 'purpose mismatch');
        }

        return [
            'payload' => $payload,
            'signatures' => $verified,
            'hybrid' => $hasClassical && $hasPQ,
        ];
    }

    /**
     * @param callable(string): string $reader returns raw bytes for each manifest path
     * @param array{policy?: string, expectedIssuer?: ?string, expectedClientId?: ?string, expectedPurpose?: ?string, strictAllSignatures?: bool} $options
     * @return array{payload: array<string, mixed>, signatures: list<array{alg: string, kid: string}>, hybrid: bool}
     */
    public function verifyFiles(string $envelopeBytes, callable $reader, array $options = []): array
    {
        $vm = $this->verifyEnvelope($envelopeBytes, $options);
        foreach ($vm['payload']['files'] as $fd) {
            $bytes = $reader($fd['path']);
            self::compareDigests($fd, $bytes);
        }
        return $vm;
    }

    /**
     * @param array{policy?: string, expectedIssuer?: ?string, expectedClientId?: ?string, expectedPurpose?: ?string, strictAllSignatures?: bool} $options
     * @return array{payload: array<string, mixed>, signatures: list<array{alg: string, kid: string}>, hybrid: bool}
     */
    public function verifySignedZip(string $zipFilePath, array $options = []): array
    {
        $zip = new ZipArchive();
        if ($zip->open($zipFilePath) !== true) {
            throw new FileSignException(FileSignException::REASON_MALFORMED, 'failed to open zip');
        }
        try {
            $manifestIdx = null;
            $entries = [];
            for ($i = 0; $i < $zip->numFiles; $i++) {
                $name = $zip->getNameIndex($i);
                if (!is_string($name)) {
                    throw new FileSignException(FileSignException::REASON_MALFORMED, 'unreadable zip entry');
                }
                if ($name === self::ZIP_MANIFEST_PATH) {
                    if ($manifestIdx !== null) {
                        throw new FileSignException(FileSignException::REASON_MALFORMED, 'duplicate manifest entry');
                    }
                    $manifestIdx = $i;
                    continue;
                }
                if (str_ends_with($name, '/')) {
                    throw new FileSignException(FileSignException::REASON_UNEXPECTED_FILE, "unexpected dir: {$name}");
                }
                self::validatePath($name);
                if (isset($entries[$name])) {
                    throw new FileSignException(FileSignException::REASON_MALFORMED, "duplicate zip entry: {$name}");
                }
                $entries[$name] = $i;
            }
            if ($manifestIdx === null) {
                throw new FileSignException(FileSignException::REASON_FILE_MISSING, 'zip missing manifest');
            }
            $manifestBytes = $zip->getFromIndex($manifestIdx);
            if (!is_string($manifestBytes)) {
                throw new FileSignException(FileSignException::REASON_MALFORMED, 'cannot read manifest');
            }
            $vm = $this->verifyEnvelope($manifestBytes, $options);
            $expected = [];
            foreach ($vm['payload']['files'] as $fd) {
                $expected[$fd['path']] = $fd;
            }
            foreach (array_keys($entries) as $name) {
                if (!isset($expected[$name])) {
                    throw new FileSignException(FileSignException::REASON_UNEXPECTED_FILE, "unsigned zip entry: {$name}");
                }
            }
            foreach ($expected as $path => $fd) {
                if (!isset($entries[$path])) {
                    throw new FileSignException(FileSignException::REASON_FILE_MISSING, "missing zip entry: {$path}");
                }
                $data = $zip->getFromIndex($entries[$path]);
                if (!is_string($data)) {
                    throw new FileSignException(FileSignException::REASON_MALFORMED, "cannot read entry: {$path}");
                }
                self::compareDigests($fd, $data);
            }
            return $vm;
        } finally {
            $zip->close();
        }
    }

    public static function validatePath(string $path): void
    {
        if ($path === '' || strlen($path) > 512 || $path === self::ZIP_MANIFEST_PATH) {
            throw new FileSignException(FileSignException::REASON_INVALID_PATH, "invalid path: {$path}");
        }
        if (str_starts_with($path, '/') || str_ends_with($path, '/') || str_contains($path, '\\')) {
            throw new FileSignException(FileSignException::REASON_INVALID_PATH, "unsafe path: {$path}");
        }
        foreach (explode('/', $path) as $seg) {
            if ($seg === '' || $seg === '.' || $seg === '..' || !preg_match('/^[A-Za-z0-9._-]+$/', $seg)) {
                throw new FileSignException(FileSignException::REASON_INVALID_PATH, "invalid path segment: {$path}");
            }
        }
    }

    /**
     * @param array<string, mixed> $fd
     */
    private static function compareDigests(array $fd, string $bytes): void
    {
        if (strlen($bytes) !== $fd['sizeBytes']) {
            throw new FileSignException(FileSignException::REASON_SIZE_MISMATCH, "size mismatch for {$fd['path']}");
        }
        $got256 = hash('sha256', $bytes, true);
        $got512 = hash('sha512', $bytes, true);
        $want256 = self::decodeB64Url((string) $fd['sha256']);
        $want512 = self::decodeB64Url((string) $fd['sha512']);
        if (!hash_equals($want256, $got256) || !hash_equals($want512, $got512)) {
            throw new FileSignException(FileSignException::REASON_DIGEST_MISMATCH, "digest mismatch for {$fd['path']}");
        }
    }

    /**
     * @param array<string, mixed> $jwk
     * @return array{kid: string, alg: string, key: mixed}|null
     */
    private static function parseJwk(array $jwk): ?array
    {
        $kid = (string) ($jwk['kid'] ?? '');
        if (!preg_match('/^[A-Za-z0-9._-]{1,64}$/', $kid)) {
            return null;
        }
        $use = (string) ($jwk['use'] ?? 'sig');
        if ($use !== '' && $use !== 'sig') {
            return null;
        }
        $kty = (string) ($jwk['kty'] ?? '');
        if ($kty === 'OKP') {
            $alg = (string) (($jwk['alg'] ?? '') ?: 'EdDSA');
            if (($jwk['crv'] ?? '') !== 'Ed25519' || $alg !== 'EdDSA') {
                return null;
            }
            $raw = self::decodeB64Url((string) ($jwk['x'] ?? ''));
            if (strlen($raw) !== SODIUM_CRYPTO_SIGN_PUBLICKEYBYTES) {
                throw new FileSignException(FileSignException::REASON_MALFORMED, "invalid Ed25519 key {$kid}");
            }
            return ['kid' => $kid, 'alg' => 'EdDSA', 'key' => $raw];
        }
        if ($kty === 'RSA') {
            $alg = (string) (($jwk['alg'] ?? '') ?: 'RS256');
            if ($alg !== 'RS256') {
                return null;
            }
            $n = self::decodeB64Url((string) ($jwk['n'] ?? ''));
            $e = self::decodeB64Url((string) ($jwk['e'] ?? ''));
            $pem = self::rsaPublicPem($n, $e);
            $key = openssl_pkey_get_public($pem);
            if ($key === false) {
                throw new FileSignException(FileSignException::REASON_MALFORMED, "invalid RSA key {$kid}");
            }
            return ['kid' => $kid, 'alg' => 'RS256', 'key' => $key];
        }
        if ($kty === 'AKP') {
            if (($jwk['alg'] ?? '') !== 'ML-DSA-65') {
                return null;
            }
            $raw = self::decodeB64Url((string) ($jwk['pub'] ?? ''));
            if (strlen($raw) !== self::ML_DSA_65_PUB_BYTES) {
                throw new FileSignException(FileSignException::REASON_MALFORMED, "invalid ML-DSA-65 key {$kid}");
            }
            $spki = hex2bin(self::ML_DSA_65_SPKI_PREFIX) . $raw;
            $pem = "-----BEGIN PUBLIC KEY-----\n" . chunk_split(base64_encode($spki), 64, "\n") . "-----END PUBLIC KEY-----\n";
            $key = openssl_pkey_get_public($pem);
            if ($key === false) {
                throw new FileSignException(FileSignException::REASON_MALFORMED, "OpenSSL cannot load ML-DSA-65 key {$kid}");
            }
            return ['kid' => $kid, 'alg' => 'ML-DSA-65', 'key' => $key];
        }
        return null;
    }

    private static function verifyKeySignature(string $alg, mixed $key, string $msg, string $sig): bool
    {
        if ($alg === 'EdDSA') {
            return strlen($sig) === SODIUM_CRYPTO_SIGN_BYTES
                && is_string($key)
                && sodium_crypto_sign_verify_detached($sig, $msg, $key);
        }
        if ($alg === 'RS256') {
            return openssl_verify($msg, $sig, $key, OPENSSL_ALGO_SHA256) === 1;
        }
        if ($alg === 'ML-DSA-65') {
            return strlen($sig) === self::ML_DSA_65_SIG_BYTES
                && openssl_verify($msg, $sig, $key, 0) === 1;
        }
        return false;
    }

    private static function decodeB64Url(string $s): string
    {
        if ($s === '' || !preg_match('/^[A-Za-z0-9_-]+$/', $s)) {
            throw new FileSignException(FileSignException::REASON_MALFORMED, 'non-canonical base64url');
        }
        $pad = (4 - (strlen($s) % 4)) % 4;
        $raw = base64_decode(strtr($s, '-_', '+/') . str_repeat('=', $pad), true);
        if (!is_string($raw) || rtrim(strtr(base64_encode($raw), '+/', '-_'), '=') !== $s) {
            throw new FileSignException(FileSignException::REASON_MALFORMED, 'non-canonical base64url bits');
        }
        return $raw;
    }

    private static function rsaPublicPem(string $n, string $e): string
    {
        $asnInt = static function (string $b): string {
            $b = ltrim($b, "\x00");
            if ($b === '' || (ord($b[0]) & 0x80) !== 0) {
                $b = "\x00" . $b;
            }
            return "\x02" . self::derLen(strlen($b)) . $b;
        };
        $rsaSeq = $asnInt($n) . $asnInt($e);
        $rsaPub = "\x30" . self::derLen(strlen($rsaSeq)) . $rsaSeq;
        $bitStr = "\x03" . self::derLen(strlen($rsaPub) + 1) . "\x00" . $rsaPub;
        $algId = "\x30\x0d\x06\x09\x2a\x86\x48\x86\xf7\x0d\x01\x01\x01\x05\x00";
        $spki = "\x30" . self::derLen(strlen($algId . $bitStr)) . $algId . $bitStr;
        return "-----BEGIN PUBLIC KEY-----\n" . chunk_split(base64_encode($spki), 64, "\n") . "-----END PUBLIC KEY-----\n";
    }

    private static function derLen(int $len): string
    {
        if ($len < 128) {
            return chr($len);
        }
        $hex = dechex($len);
        if (strlen($hex) % 2 !== 0) {
            $hex = '0' . $hex;
        }
        $bytes = hex2bin($hex);
        return chr(0x80 | strlen($bytes)) . $bytes;
    }
}
