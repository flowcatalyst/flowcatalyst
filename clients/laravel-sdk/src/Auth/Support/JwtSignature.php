<?php

declare(strict_types=1);

namespace FlowCatalyst\Auth\Support;

/**
 * Shared RS256/EdDSA JWT signature verification against JWKS, used by both
 * {@see AccessTokenValidator} (Bearer access tokens) and
 * {@see IdTokenValidator} (OIDC id_tokens issued at login/refresh).
 *
 * Only the structural/cryptographic part lives here — the token's spelling,
 * kid lookup and `openssl_verify` (RS256, and ML-DSA-65 where the PHP/OpenSSL
 * build can do it) or `sodium_crypto_sign_verify_detached` (EdDSA). Callers apply their own claim policy (exp/nbf/iss/aud/
 * sub) to the returned payload; this class never decides whether a token is
 * *authoritative*, only whether it is *genuine*.
 *
 * Implemented without a JWT library to keep the dependency surface small and
 * avoid security-advisory churn in the JWT-library ecosystem.
 */
final class JwtSignature
{
    /**
     * Algorithms an ID token or access token may be signed with. ML-DSA-65 is
     * listed, but verifies only where {@see self::mlDsaSupported()} (PHP 8.4+
     * with an OpenSSL that has ML-DSA); anywhere else it is refused.
     */
    public const ALGS_PLATFORM = ['RS256', 'EdDSA', 'Ed25519', 'ML-DSA-65'];

    /** RFC 9964: ML-DSA-65 public key and signature sizes. */
    private const MLDSA65_PUBLIC_KEY_BYTES = 1952;
    private const MLDSA65_SIGNATURE_BYTES = 3309;
    /** DER SubjectPublicKeyInfo prefix for an ML-DSA-65 public key (OID 2.16.840.1.101.3.4.3.18); the 1952 raw bytes follow. */
    private const MLDSA65_SPKI_PREFIX_HEX = '308207b2300b0609608648016503040312038207a100';

    private static ?bool $mlDsaSupported = null;

    /**
     * Verify `$jwt`'s signature against the JWKS for `$baseUrl`.
     *
     * `$allowedAlgs` is the set of header `alg` values the caller accepts
     * (default RS256 only, so a caller must opt in to EdDSA). `EdDSA` (RFC 8037)
     * and `Ed25519` (RFC 9864, the fully-specified name) are the same
     * algorithm. The alg is bound to the key type: RS256 only ever verifies
     * against RSA JWKs, EdDSA only against OKP/Ed25519 JWKs, ML-DSA-65 only
     * against AKP JWKs that name `alg` ML-DSA-65. Every other alg (none, HS*,
     * ES*, PS*, ML-DSA-44/87) is refused.
     *
     * @param list<string> $allowedAlgs
     * @return array{header: array<string, mixed>, payload: array<string, mixed>}|null
     *   null on any structural or cryptographic failure (malformed token,
     *   unsupported alg, unknown kid, or a signature that does not verify).
     */
    public static function verify(string $jwt, JwksCache $jwks, string $baseUrl, array $allowedAlgs = ['RS256']): ?array
    {
        // Only the spelling the platform issued verifies (docs/wire-contract.md,
        // "Token spelling"): b64uDecode re-pads, reads '+' and '/', skips
        // whitespace and ignores the spare bits, so the text is checked first.
        if (!self::isCanonicalCompact($jwt)) {
            return null;
        }
        $parts = explode('.', $jwt);
        if (count($parts) !== 3) {
            return null;
        }
        [$header64, $payload64, $signature64] = $parts;

        $header = self::b64uJson($header64);
        $payload = self::b64uJson($payload64);
        $signature = self::b64uDecode($signature64);
        if ($header === null || $payload === null || $signature === '') {
            return null;
        }
        $alg = $header['alg'] ?? null;
        if (!is_string($alg) || !in_array($alg, $allowedAlgs, true)) {
            return null;
        }
        $kid = $header['kid'] ?? null;
        if ($kid !== null && (!is_string($kid) || $kid === '')) {
            return null;
        }

        $signingInput = "{$header64}.{$payload64}";
        if ($alg === 'RS256') {
            if ($kid === null) {
                return null;
            }
            $jwk = self::lookupKey($jwks, $baseUrl, $kid);
            if ($jwk === null) {
                return null;
            }
            $pem = self::jwkToPem($jwk);
            if ($pem === null) {
                return null;
            }
            if (openssl_verify($signingInput, $signature, $pem, OPENSSL_ALGO_SHA256) !== 1) {
                return null;
            }
            return ['header' => $header, 'payload' => $payload];
        }

        if ($alg === 'EdDSA' || $alg === 'Ed25519') {
            if (!function_exists('sodium_crypto_sign_verify_detached')) {
                // Fail closed: never fall back to accepting the token unverified.
                return self::refuse('EdDSA token cannot be verified: ext-sodium is not available (it is bundled with PHP; enable it)');
            }
            if (strlen($signature) !== SODIUM_CRYPTO_SIGN_BYTES) {
                return null;
            }
            if ($kid !== null) {
                $jwk = self::lookupKey($jwks, $baseUrl, $kid);
                $candidates = $jwk === null ? [] : [$jwk];
            } else {
                $candidates = array_values($jwks->keys($baseUrl));
            }
            foreach ($candidates as $jwk) {
                $pk = self::ed25519PublicKey($jwk);
                if ($pk === null) {
                    continue;
                }
                try {
                    $ok = sodium_crypto_sign_verify_detached($signature, $signingInput, $pk);
                } catch (\Throwable) {
                    $ok = false;
                }
                if ($ok) {
                    return ['header' => $header, 'payload' => $payload];
                }
            }
            return null;
        }

        if ($alg === 'ML-DSA-65') {
            return self::verifyMlDsa65($header, $payload, $signingInput, $signature, $kid, $jwks, $baseUrl);
        }

        return null;
    }

    /**
     * Whether this PHP's OpenSSL can verify ML-DSA-65 (pure ML-DSA, no digest,
     * through `openssl_verify` with algorithm 0). Probed once per process: an
     * all-zero key and signature must come back as "does not verify" (0), not
     * as an error. PHP 8.2/8.3 and builds whose OpenSSL lacks ML-DSA answer -1/false.
     */
    public static function mlDsaSupported(): bool
    {
        if (self::$mlDsaSupported !== null) {
            return self::$mlDsaSupported;
        }
        $key = self::mlDsaPublicKey(str_repeat("\0", self::MLDSA65_PUBLIC_KEY_BYTES));
        $result = $key === null
            ? null
            : @openssl_verify('capability probe', str_repeat("\0", self::MLDSA65_SIGNATURE_BYTES), $key, 0);
        while (openssl_error_string() !== false) {
            // drain the error queue the probe filled
        }
        return self::$mlDsaSupported = ($result === 0);
    }

    /** @return \OpenSSLAsymmetricKey|null */
    private static function mlDsaPublicKey(string $raw): ?\OpenSSLAsymmetricKey
    {
        $spki = hex2bin(self::MLDSA65_SPKI_PREFIX_HEX) . $raw;
        $pem = "-----BEGIN PUBLIC KEY-----\n"
            . chunk_split(base64_encode($spki), 64, "\n")
            . "-----END PUBLIC KEY-----\n";
        $key = @openssl_pkey_get_public($pem);
        while (openssl_error_string() !== false) {
            // drain
        }
        return $key === false ? null : $key;
    }

    /**
     * @param array<string, mixed> $header
     * @param array<string, mixed> $payload
     * @return array{header: array<string, mixed>, payload: array<string, mixed>}|null
     */
    private static function verifyMlDsa65(array $header, array $payload, string $signingInput, string $signature, ?string $kid, JwksCache $jwks, string $baseUrl): ?array
    {
        if ($kid === null || strlen($signature) !== self::MLDSA65_SIGNATURE_BYTES) {
            return null;
        }
        $jwk = self::lookupKey($jwks, $baseUrl, $kid);
        if ($jwk === null) {
            return null;
        }
        // AKP key, alg exactly ML-DSA-65 (RFC 9964), a canonical 1952-byte `pub`, never a private key.
        if (($jwk['kty'] ?? null) !== 'AKP' || ($jwk['alg'] ?? null) !== 'ML-DSA-65'
            || isset($jwk['priv']) || !is_string($jwk['pub'] ?? null)) {
            return null;
        }
        $raw = self::decodeCanonical($jwk['pub']);
        if ($raw === null || strlen($raw) !== self::MLDSA65_PUBLIC_KEY_BYTES) {
            return null;
        }
        if (!self::mlDsaSupported()) {
            // Fail closed: never accept what cannot be verified.
            return self::refuse(
                'ML-DSA-65 token cannot be verified: this PHP (' . PHP_VERSION . ', ' . OPENSSL_VERSION_TEXT . ') '
                . "has no OpenSSL ML-DSA verification (needs PHP 8.4+ built against OpenSSL 3.5+; tested: PHP 8.4.28 and 8.6.0 with OpenSSL 4.1.0). "
                . 'Set the OAuth client to RS256 or EdDSA.',
            );
        }
        $key = self::mlDsaPublicKey($raw);
        if ($key === null) {
            return null;
        }
        $ok = @openssl_verify($signingInput, $signature, $key, 0);
        while (openssl_error_string() !== false) {
            // drain
        }
        return $ok === 1 ? ['header' => $header, 'payload' => $payload] : null;
    }

    /** Log why a token was refused (never throws, even outside a Laravel app) and return null. */
    private static function refuse(string $reason): null
    {
        try {
            \Illuminate\Support\Facades\Log::warning('FlowCatalyst JWT refused: ' . $reason);
        } catch (\Throwable) {
            // No logger available; the null return is the refusal.
        }
        return null;
    }

    /**
     * @return array<string, mixed>|null the JWK for `$kid`, refetching the JWKS
     *   once (rate-limited inside JwksCache) when the kid is unknown.
     */
    private static function lookupKey(JwksCache $jwks, string $baseUrl, string $kid): ?array
    {
        $keys = $jwks->keys($baseUrl);
        if (!isset($keys[$kid])) {
            // JWKS may have rotated since cache fill: one forced refetch per
            // issuer per window (rate-limited inside JwksCache, before any
            // signature check), keeping the cached set if the refetch fails.
            try {
                $keys = $jwks->keysAfterUnknownKid($baseUrl);
            } catch (\Throwable) {
                return null;
            }
            if (!isset($keys[$kid])) {
                return null;
            }
        }
        return $keys[$kid];
    }

    /**
     * The 32-byte public key of an OKP/Ed25519 JWK, or null for any other key
     * (wrong kty/crv, or an `x` that is not canonical base64url of 32 bytes).
     *
     * @param array<string, mixed> $jwk
     */
    private static function ed25519PublicKey(array $jwk): ?string
    {
        if (($jwk['kty'] ?? null) !== 'OKP' || ($jwk['crv'] ?? null) !== 'Ed25519' || !is_string($jwk['x'] ?? null)) {
            return null;
        }
        $x = self::decodeCanonical($jwk['x']);
        return $x !== null && strlen($x) === SODIUM_CRYPTO_SIGN_PUBLICKEYBYTES ? $x : null;
    }

    /**
     * Whether `$segment` is canonical base64url (RFC 7515 §2): the URL-safe
     * alphabet only (no `=`, `+`, `/`, whitespace or line break) and the spare
     * low bits of its last character zero, which is exactly when encoding its
     * bytes gives it back. A standard encoder writes nothing else, so every
     * token the platform issues is canonical.
     */
    public static function isCanonical(string $segment): bool
    {
        if (strlen($segment) % 4 === 1 || preg_match('/\A[A-Za-z0-9_-]*\z/', $segment) !== 1) {
            return false;
        }
        return self::b64uEncode(self::b64uDecode($segment)) === $segment;
    }

    /** Whether `$jwt` is three dot-separated segments, each canonical base64url. */
    public static function isCanonicalCompact(string $jwt): bool
    {
        $parts = explode('.', $jwt);
        if (count($parts) !== 3) {
            return false;
        }
        foreach ($parts as $part) {
            if (!self::isCanonical($part)) {
                return false;
            }
        }
        return true;
    }

    /** The bytes of a canonical base64url segment, or null when it is not one. */
    public static function decodeCanonical(string $segment): ?string
    {
        return self::isCanonical($segment) ? self::b64uDecode($segment) : null;
    }

    public static function b64uEncode(string $raw): string
    {
        return rtrim(strtr(base64_encode($raw), '+/', '-_'), '=');
    }

    /**
     * Lenient: re-pads, reads the standard alphabet, skips whitespace and
     * ignores the spare bits. For a signed value, check {@see isCanonical()}
     * first (verify() does); the JWKS's own `n` and `e` are read with it as is.
     */
    public static function b64uDecode(string $s): string
    {
        $remainder = strlen($s) % 4;
        if ($remainder > 0) {
            $s .= str_repeat('=', 4 - $remainder);
        }
        $decoded = base64_decode(strtr($s, '-_', '+/'), true);
        return $decoded === false ? '' : $decoded;
    }

    /**
     * @return array<string, mixed>|null
     */
    public static function b64uJson(string $s): ?array
    {
        $raw = self::b64uDecode($s);
        if ($raw === '') {
            return null;
        }
        try {
            $decoded = json_decode($raw, true, 512, JSON_THROW_ON_ERROR);
        } catch (\Throwable) {
            return null;
        }
        return is_array($decoded) ? $decoded : null;
    }

    /**
     * Convert an RSA JWK (n, e) to a PEM-encoded SubjectPublicKeyInfo so we
     * can hand it to `openssl_verify`. Pure DER assembly; no external libs.
     *
     * @param array<string, mixed> $jwk
     */
    private static function jwkToPem(array $jwk): ?string
    {
        if (($jwk['kty'] ?? null) !== 'RSA' || !isset($jwk['n'], $jwk['e'])) {
            return null;
        }
        if (!is_string($jwk['n']) || !is_string($jwk['e'])) {
            return null;
        }
        $n = self::b64uDecode($jwk['n']);
        $e = self::b64uDecode($jwk['e']);
        if ($n === '' || $e === '') {
            return null;
        }

        $rsaPubKey = self::derSequence(
            self::derInteger($n) . self::derInteger($e),
        );
        // AlgorithmIdentifier OID: rsaEncryption (1.2.840.113549.1.1.1) + NULL params.
        $algorithmIdentifier = self::derSequence(
            "\x06\x09\x2a\x86\x48\x86\xf7\x0d\x01\x01\x01\x05\x00",
        );
        $bitString = self::derBitString($rsaPubKey);
        $spki = self::derSequence($algorithmIdentifier . $bitString);

        return "-----BEGIN PUBLIC KEY-----\n"
            . chunk_split(base64_encode($spki), 64, "\n")
            . "-----END PUBLIC KEY-----\n";
    }

    private static function derLength(int $length): string
    {
        if ($length < 0x80) {
            return chr($length);
        }
        $bytes = ltrim(pack('N', $length), "\x00");
        return chr(0x80 | strlen($bytes)) . $bytes;
    }

    private static function derSequence(string $contents): string
    {
        return "\x30" . self::derLength(strlen($contents)) . $contents;
    }

    private static function derInteger(string $bytes): string
    {
        // INTEGER must be twos-complement; for positive integers with MSB set
        // we have to prepend a zero byte to keep them positive.
        if ($bytes !== '' && (ord($bytes[0]) & 0x80) !== 0) {
            $bytes = "\x00" . $bytes;
        }
        return "\x02" . self::derLength(strlen($bytes)) . $bytes;
    }

    private static function derBitString(string $bytes): string
    {
        return "\x03" . self::derLength(strlen($bytes) + 1) . "\x00" . $bytes;
    }
}
