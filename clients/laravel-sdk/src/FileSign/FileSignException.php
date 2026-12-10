<?php

declare(strict_types=1);

namespace FlowCatalyst\FileSign;

use RuntimeException;
use Throwable;

final class FileSignException extends RuntimeException
{
    public const REASON_ENVELOPE_TOO_LARGE = 'envelope_too_large';
    public const REASON_MALFORMED = 'malformed';
    public const REASON_UNSUPPORTED_VERSION = 'unsupported_version';
    public const REASON_UNSUPPORTED_ALG = 'unsupported_alg';
    public const REASON_UNKNOWN_KEY = 'unknown_key';
    public const REASON_KEY_ALG_MISMATCH = 'key_alg_mismatch';
    public const REASON_INVALID_SIGNATURE = 'invalid_signature';
    public const REASON_POLICY_NOT_MET = 'policy_not_met';
    public const REASON_ISSUER_MISMATCH = 'issuer_mismatch';
    public const REASON_CLIENT_MISMATCH = 'client_mismatch';
    public const REASON_PURPOSE_MISMATCH = 'purpose_mismatch';
    public const REASON_DIGEST_MISMATCH = 'digest_mismatch';
    public const REASON_SIZE_MISMATCH = 'size_mismatch';
    public const REASON_FILE_MISSING = 'file_missing';
    public const REASON_UNEXPECTED_FILE = 'unexpected_file';
    public const REASON_INVALID_PATH = 'invalid_path';

    public function __construct(
        private readonly string $reason,
        string $detail,
        ?Throwable $previous = null,
    ) {
        parent::__construct("filesign: {$reason}: {$detail}", 0, $previous);
    }

    public function reason(): string
    {
        return $this->reason;
    }
}
