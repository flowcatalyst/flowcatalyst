<?php

declare(strict_types=1);

namespace FlowCatalyst\DTOs\Responses;

/**
 * Result of POST /api/applications/{appCode}/searchable-keys/sync.
 */
final class SearchableKeysSyncResult
{
    /**
     * @param string[] $syncedCodes The listed keys, each once, in payload order
     */
    public function __construct(
        public readonly string $applicationCode,
        public readonly int $created,
        public readonly int $updated,
        public readonly int $deleted,
        public readonly int $unchanged,
        public readonly array $syncedCodes,
    ) {}

    /**
     * @param array<string, mixed> $data
     */
    public static function fromArray(array $data): self
    {
        /** @var string[] $syncedCodes */
        $syncedCodes = $data['syncedCodes'] ?? [];
        return new self(
            applicationCode: (string) ($data['applicationCode'] ?? ''),
            created: (int) ($data['created'] ?? 0),
            updated: (int) ($data['updated'] ?? 0),
            deleted: (int) ($data['deleted'] ?? 0),
            unchanged: (int) ($data['unchanged'] ?? 0),
            syncedCodes: $syncedCodes,
        );
    }
}
