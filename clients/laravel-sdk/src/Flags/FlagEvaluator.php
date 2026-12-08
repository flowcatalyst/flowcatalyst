<?php

declare(strict_types=1);

namespace FlowCatalyst\Flags;

/**
 * Pure, deterministic feature-flag evaluator conforming to
 * flowcatalyst-framework/docs/contracts/flags.md and conformance/flags/evaluation.json.
 */
final class FlagEvaluator
{
    private const SEMVER_PATTERN = '/^v?(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?(?:\+([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?$/';

    /**
     * Evaluate one flag definition against its runtime snapshot state (or null if absent).
     *
     * @param array<string, mixed>|null $state
     */
    public static function evaluate(FlagDefinition $def, ?array $state, EvalContext $ctx): EvalResult
    {
        // Step 1: Absent from snapshot -> code default.
        if ($state === null) {
            return new EvalResult($def->defaultValue, EvalResult::REASON_CODE_DEFAULT);
        }

        // Step 2: Master kill switch -> offValue (nothing overrides kill switch).
        if (!empty($state['killed'])) {
            return new EvalResult($def->offValue(), EvalResult::REASON_KILLED);
        }

        $salt = is_string($state['salt'] ?? null) ? $state['salt'] : '';

        // Step 3: Per-client override (lookup by clientId OR clientIdentifier alias).
        $override = self::findClientOverride($state['clientOverrides'] ?? null, $ctx->client);
        if ($override !== null) {
            $subRules = is_array($override['subRules'] ?? null) ? $override['subRules'] : [];
            $matched = self::matchRules($def->key, $salt, $subRules, $ctx);
            if ($matched !== null) {
                return self::checkedResult($def, $matched['value'], EvalResult::REASON_CLIENT_RULE, $matched['id']);
            }
            if (array_key_exists('value', $override) && $override['value'] !== null) {
                return self::checkedResult($def, $override['value'], EvalResult::REASON_CLIENT_OVERRIDE);
            }
        }

        // Step 4: Global targeting rules (ordered, first match wins).
        $rules = is_array($state['rules'] ?? null) ? $state['rules'] : [];
        $matched = self::matchRules($def->key, $salt, $rules, $ctx);
        if ($matched !== null) {
            return self::checkedResult($def, $matched['value'], EvalResult::REASON_GLOBAL_RULE, $matched['id']);
        }

        // Step 5: Global default override or code default.
        if (array_key_exists('defaultValue', $state) && $state['defaultValue'] !== null) {
            return self::checkedResult($def, $state['defaultValue'], EvalResult::REASON_GLOBAL_DEFAULT);
        }

        return new EvalResult($def->defaultValue, EvalResult::REASON_CODE_DEFAULT);
    }

    /**
     * Evaluate every code-declared flag with exposeToClient=true into a flat map safe for clients.
     *
     * @param list<FlagDefinition> $definitions
     * @param array<string, mixed>|null $snapshot
     * @return array{revision: string, flags: array<string, bool|string>}
     */
    public static function evaluateClientExposed(array $definitions, ?array $snapshot, EvalContext $ctx): array
    {
        $byKey = self::indexSnapshotFlags($snapshot);
        $out = [];
        foreach ($definitions as $def) {
            if (!$def->exposeToClient) {
                continue;
            }
            $out[$def->key] = self::evaluate($def, $byKey[$def->key] ?? null, $ctx)->value;
        }
        $revision = is_string($snapshot['revision'] ?? null) ? $snapshot['revision'] : '';

        return [
            'revision' => $revision,
            'flags' => $out,
        ];
    }

    /**
     * @param array<string, mixed>|null $snapshot
     * @return array<string, array<string, mixed>>
     */
    public static function indexSnapshotFlags(?array $snapshot): array
    {
        if ($snapshot === null || !is_array($snapshot['flags'] ?? null)) {
            return [];
        }
        $byKey = [];
        foreach ($snapshot['flags'] as $flag) {
            if (is_array($flag) && is_string($flag['key'] ?? null)) {
                $byKey[$flag['key']] = $flag;
            }
        }

        return $byKey;
    }

    private static function checkedResult(FlagDefinition $def, mixed $raw, string $reason, ?string $ruleId = null): EvalResult
    {
        if (!$def->isValidValue($raw)) {
            return new EvalResult($def->defaultValue, EvalResult::REASON_FALLBACK_ERROR);
        }

        /** @var bool|string $raw */
        return new EvalResult($raw, $reason, $ruleId);
    }

    /**
     * @param mixed $overrides
     * @return array<string, mixed>|null
     */
    private static function findClientOverride(mixed $overrides, string $client): ?array
    {
        if (!is_array($overrides) || $client === '') {
            return null;
        }
        if (isset($overrides[$client]) && is_array($overrides[$client])) {
            return $overrides[$client];
        }
        foreach ($overrides as $ov) {
            if (is_array($ov) && ($ov['clientIdentifier'] ?? null) === $client) {
                return $ov;
            }
        }

        return null;
    }

    /**
     * @param list<mixed> $rules
     * @return array{id: string, value: mixed}|null
     */
    private static function matchRules(string $flagKey, string $salt, array $rules, EvalContext $ctx): ?array
    {
        foreach ($rules as $rule) {
            if (!is_array($rule)) {
                continue;
            }
            $clauses = is_array($rule['clauses'] ?? null) ? $rule['clauses'] : [];
            $allMatch = true;
            foreach ($clauses as $clause) {
                if (!is_array($clause) || !self::matchClause($clause, $ctx)) {
                    $allMatch = false;
                    break;
                }
            }
            if (!$allMatch) {
                continue;
            }
            if (isset($rule['rollout']) && is_array($rule['rollout'])) {
                if (!self::matchRollout($flagKey, $salt, $rule['rollout'], $ctx)) {
                    continue;
                }
            }
            $id = is_string($rule['id'] ?? null) ? $rule['id'] : '';

            return [
                'id' => $id,
                'value' => $rule['value'] ?? null,
            ];
        }

        return null;
    }

    /**
     * @param array<string, mixed> $clause
     */
    private static function matchClause(array $clause, EvalContext $ctx): bool
    {
        $attr = is_string($clause['attribute'] ?? null) ? $clause['attribute'] : '';
        $op = is_string($clause['op'] ?? null) ? $clause['op'] : '';
        $values = is_array($clause['values'] ?? null) ? array_values(array_filter($clause['values'], 'is_string')) : [];

        if ($values === []) {
            return false;
        }

        if ($attr === 'role') {
            return self::matchSet($ctx->roles, $op, $values);
        }

        $val = self::resolveSingleAttr($attr, $ctx);
        if ($val === null || $val === '') {
            // Missing-attribute rule (fail-closed): every operator returns false.
            return false;
        }

        return self::matchSingle($val, $op, $values);
    }

    private static function resolveSingleAttr(string $attr, EvalContext $ctx): ?string
    {
        return match (true) {
            $attr === 'client' => $ctx->client,
            $attr === 'principal' => $ctx->principal,
            $attr === 'principalKind' => $ctx->principalKind,
            $attr === 'tier' => $ctx->tier,
            str_starts_with($attr, 'attr.') => $ctx->attrs[substr($attr, 5)] ?? null,
            default => null,
        };
    }

    /**
     * @param list<string> $values
     */
    private static function matchSingle(string $v, string $op, array $values): bool
    {
        return match ($op) {
            'eq', 'in' => in_array($v, $values, true),
            'neq', 'not_in' => !in_array($v, $values, true),
            'prefix' => self::hasAnyPrefix($v, $values),
            'semver_gte' => self::compareSemverOp($v, $values[0], '>='),
            'semver_lt' => self::compareSemverOp($v, $values[0], '<'),
            default => false,
        };
    }

    /**
     * @param list<string> $roles
     * @param list<string> $values
     */
    private static function matchSet(array $roles, string $op, array $values): bool
    {
        if ($roles === []) {
            return false;
        }

        return match ($op) {
            'eq', 'in' => self::anyRoleIn($roles, $values),
            'neq', 'not_in' => !self::anyRoleIn($roles, $values),
            'prefix' => self::anyRoleHasPrefix($roles, $values),
            default => false,
        };
    }

    /**
     * @param list<string> $values
     */
    private static function hasAnyPrefix(string $v, array $values): bool
    {
        foreach ($values as $prefix) {
            if ($prefix !== '' && str_starts_with($v, $prefix)) {
                return true;
            }
        }

        return false;
    }

    /**
     * @param list<string> $roles
     * @param list<string> $values
     */
    private static function anyRoleIn(array $roles, array $values): bool
    {
        foreach ($roles as $r) {
            if (in_array($r, $values, true)) {
                return true;
            }
        }

        return false;
    }

    /**
     * @param list<string> $roles
     * @param list<string> $values
     */
    private static function anyRoleHasPrefix(array $roles, array $values): bool
    {
        foreach ($roles as $r) {
            if (self::hasAnyPrefix($r, $values)) {
                return true;
            }
        }

        return false;
    }

    /**
     * @param array<string, mixed> $rollout
     */
    private static function matchRollout(string $flagKey, string $salt, array $rollout, EvalContext $ctx): bool
    {
        $percent = is_int($rollout['percent'] ?? null) ? $rollout['percent'] : 0;
        if ($percent <= 0) {
            return false;
        }
        if ($percent >= 100) {
            return true;
        }
        $bucketBy = is_string($rollout['bucketBy'] ?? null) && $rollout['bucketBy'] !== ''
            ? $rollout['bucketBy']
            : 'client';
        if ($bucketBy !== 'client' && $bucketBy !== 'principal' && !str_starts_with($bucketBy, 'attr.')) {
            return false;
        }
        $bucketVal = self::resolveSingleAttr($bucketBy, $ctx);
        if ($bucketVal === null || $bucketVal === '') {
            return false;
        }

        // Exact unsigned big-endian 64-bit modulo 100 using two unsigned 32-bit halves
        // (PHP ints are signed 64-bit, so naive unpack('J') % 100 would fail for high-bit digests).
        // 2^32 mod 100 = 4294967296 mod 100 = 96.
        $digest = hash('sha256', "{$salt}:{$flagKey}:{$bucketVal}", true);
        /** @var array{1: int, 2: int} $parts */
        $parts = unpack('Nhi/Nlo', substr($digest, 0, 8));
        $bucket = ((($parts['hi'] % 100) * 96) + ($parts['lo'] % 100)) % 100;

        return $bucket < $percent;
    }

    private static function compareSemverOp(string $leftRaw, string $rightRaw, string $op): bool
    {
        $left = self::parseSemver($leftRaw);
        $right = self::parseSemver($rightRaw);
        if ($left === null || $right === null) {
            return false;
        }
        $cmp = self::compareSemver($left, $right);

        return $op === '>=' ? $cmp >= 0 : $cmp < 0;
    }

    /**
     * @return array{major: int, minor: int, patch: int, pre: list<string>}|null
     */
    private static function parseSemver(string $raw): ?array
    {
        if (preg_match(self::SEMVER_PATTERN, $raw, $m) !== 1) {
            return null;
        }
        $pre = [];
        if (isset($m[4]) && $m[4] !== '') {
            $pre = explode('.', $m[4]);
            foreach ($pre as $id) {
                if (ctype_digit($id) && strlen($id) > 1 && $id[0] === '0') {
                    return null; // leading zero in numeric prerelease identifier
                }
            }
        }

        return [
            'major' => (int) $m[1],
            'minor' => (int) $m[2],
            'patch' => (int) $m[3],
            'pre' => $pre,
        ];
    }

    /**
     * @param array{major: int, minor: int, patch: int, pre: list<string>} $a
     * @param array{major: int, minor: int, patch: int, pre: list<string>} $b
     */
    private static function compareSemver(array $a, array $b): int
    {
        foreach (['major', 'minor', 'patch'] as $part) {
            if ($a[$part] !== $b[$part]) {
                return $a[$part] <=> $b[$part];
            }
        }
        $aPre = $a['pre'];
        $bPre = $b['pre'];
        if ($aPre === [] && $bPre === []) {
            return 0;
        }
        if ($aPre === []) {
            return 1; // release > prerelease
        }
        if ($bPre === []) {
            return -1;
        }
        $len = min(count($aPre), count($bPre));
        for ($i = 0; $i < $len; $i++) {
            $ai = $aPre[$i];
            $bi = $bPre[$i];
            if ($ai === $bi) {
                continue;
            }
            $aNum = ctype_digit($ai);
            $bNum = ctype_digit($bi);
            if ($aNum && $bNum) {
                return (int) $ai <=> (int) $bi;
            }
            if ($aNum) {
                return -1; // numeric < alphanumeric per SemVer 2.0.0 §11
            }
            if ($bNum) {
                return 1;
            }

            return strcmp($ai, $bi);
        }

        return count($aPre) <=> count($bPre);
    }
}
