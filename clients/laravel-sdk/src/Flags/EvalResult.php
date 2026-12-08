<?php

declare(strict_types=1);

namespace FlowCatalyst\Flags;

/**
 * Deterministic evaluation outcome (docs/contracts/flags.md §4).
 */
final class EvalResult
{
    public const REASON_CODE_DEFAULT = 'CODE_DEFAULT';
    public const REASON_KILLED = 'KILLED';
    public const REASON_CLIENT_RULE = 'CLIENT_RULE';
    public const REASON_CLIENT_OVERRIDE = 'CLIENT_OVERRIDE';
    public const REASON_GLOBAL_RULE = 'GLOBAL_RULE';
    public const REASON_GLOBAL_DEFAULT = 'GLOBAL_DEFAULT';
    public const REASON_FALLBACK_ERROR = 'FALLBACK_ERROR';

    public function __construct(
        public readonly bool|string $value,
        public readonly string $reason,
        public readonly ?string $ruleId = null,
    ) {}
}
