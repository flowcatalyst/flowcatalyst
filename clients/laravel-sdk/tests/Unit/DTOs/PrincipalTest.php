<?php

declare(strict_types=1);

namespace FlowCatalyst\Tests\Unit\DTOs;

use FlowCatalyst\DTOs\Principal;
use PHPUnit\Framework\TestCase;

/** `synthetic` and `generatedPassword` of the platform's principal response. */
final class PrincipalTest extends TestCase
{
    private const ROW = [
        'id' => 'prn_1',
        'type' => 'USER',
        'name' => 'Tester',
        'active' => true,
        'roles' => [],
        'isAnchorUser' => false,
        'grantedClientIds' => [],
    ];

    public function test_synthetic_and_generated_password_are_read_and_written(): void
    {
        $p = Principal::fromArray(self::ROW + ['synthetic' => true, 'generatedPassword' => 'pw-once']);
        self::assertTrue($p->synthetic);
        self::assertSame('pw-once', $p->generatedPassword);
        self::assertTrue($p->toArray()['synthetic']);
        self::assertSame('pw-once', $p->toArray()['generatedPassword']);
    }

    public function test_absent_means_not_synthetic_and_no_password(): void
    {
        $p = Principal::fromArray(self::ROW);
        self::assertFalse($p->synthetic);
        self::assertNull($p->generatedPassword);
    }
}
