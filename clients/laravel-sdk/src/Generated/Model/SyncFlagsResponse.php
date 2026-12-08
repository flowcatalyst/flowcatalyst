<?php

namespace FlowCatalyst\Generated\Model;

class SyncFlagsResponse
{
    /**
     * @var array
     */
    protected $initialized = [];
    public function isInitialized($property): bool
    {
        return array_key_exists($property, $this->initialized);
    }
    /**
     * A URL to the JSON Schema for this object.
     *
     * @var string|null
     */
    protected $dollarSchema;
    /**
     * @var string|null
     */
    protected $applicationCode;
    /**
     * @var int|null
     */
    protected $created;
    /**
     * @var int|null
     */
    protected $orphaned;
    /**
     * @var string|null
     */
    protected $revision;
    /**
     * @var list<string>|null
     */
    protected $syncedKeys;
    /**
     * @var int|null
     */
    protected $updated;
    /**
     * A URL to the JSON Schema for this object.
     *
     * @return string|null
     */
    public function getDollarSchema(): ?string
    {
        return $this->dollarSchema;
    }
    /**
     * A URL to the JSON Schema for this object.
     *
     * @param string|null $dollarSchema
     *
     * @return self
     */
    public function setDollarSchema(?string $dollarSchema): self
    {
        $this->initialized['dollarSchema'] = true;
        $this->dollarSchema = $dollarSchema;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getApplicationCode(): ?string
    {
        return $this->applicationCode;
    }
    /**
     * @param string|null $applicationCode
     *
     * @return self
     */
    public function setApplicationCode(?string $applicationCode): self
    {
        $this->initialized['applicationCode'] = true;
        $this->applicationCode = $applicationCode;
        return $this;
    }
    /**
     * @return int|null
     */
    public function getCreated(): ?int
    {
        return $this->created;
    }
    /**
     * @param int|null $created
     *
     * @return self
     */
    public function setCreated(?int $created): self
    {
        $this->initialized['created'] = true;
        $this->created = $created;
        return $this;
    }
    /**
     * @return int|null
     */
    public function getOrphaned(): ?int
    {
        return $this->orphaned;
    }
    /**
     * @param int|null $orphaned
     *
     * @return self
     */
    public function setOrphaned(?int $orphaned): self
    {
        $this->initialized['orphaned'] = true;
        $this->orphaned = $orphaned;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getRevision(): ?string
    {
        return $this->revision;
    }
    /**
     * @param string|null $revision
     *
     * @return self
     */
    public function setRevision(?string $revision): self
    {
        $this->initialized['revision'] = true;
        $this->revision = $revision;
        return $this;
    }
    /**
     * @return list<string>|null
     */
    public function getSyncedKeys(): ?array
    {
        return $this->syncedKeys;
    }
    /**
     * @param list<string>|null $syncedKeys
     *
     * @return self
     */
    public function setSyncedKeys(?array $syncedKeys): self
    {
        $this->initialized['syncedKeys'] = true;
        $this->syncedKeys = $syncedKeys;
        return $this;
    }
    /**
     * @return int|null
     */
    public function getUpdated(): ?int
    {
        return $this->updated;
    }
    /**
     * @param int|null $updated
     *
     * @return self
     */
    public function setUpdated(?int $updated): self
    {
        $this->initialized['updated'] = true;
        $this->updated = $updated;
        return $this;
    }
}