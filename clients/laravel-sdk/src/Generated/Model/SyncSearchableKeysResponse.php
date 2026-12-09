<?php

namespace FlowCatalyst\Generated\Model;

class SyncSearchableKeysResponse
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
     * Keys removed (removeUnlisted)
     *
     * @var int|null
     */
    protected $deleted;
    /**
     * The listed keys, each once, in payload order
     *
     * @var list<string>|null
     */
    protected $syncedCodes;
    /**
     * Listed keys that were already declared
     *
     * @var int|null
     */
    protected $unchanged;
    /**
     * Always 0: a key has nothing to update
     *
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
     * Keys removed (removeUnlisted)
     *
     * @return int|null
     */
    public function getDeleted(): ?int
    {
        return $this->deleted;
    }
    /**
     * Keys removed (removeUnlisted)
     *
     * @param int|null $deleted
     *
     * @return self
     */
    public function setDeleted(?int $deleted): self
    {
        $this->initialized['deleted'] = true;
        $this->deleted = $deleted;
        return $this;
    }
    /**
     * The listed keys, each once, in payload order
     *
     * @return list<string>|null
     */
    public function getSyncedCodes(): ?array
    {
        return $this->syncedCodes;
    }
    /**
     * The listed keys, each once, in payload order
     *
     * @param list<string>|null $syncedCodes
     *
     * @return self
     */
    public function setSyncedCodes(?array $syncedCodes): self
    {
        $this->initialized['syncedCodes'] = true;
        $this->syncedCodes = $syncedCodes;
        return $this;
    }
    /**
     * Listed keys that were already declared
     *
     * @return int|null
     */
    public function getUnchanged(): ?int
    {
        return $this->unchanged;
    }
    /**
     * Listed keys that were already declared
     *
     * @param int|null $unchanged
     *
     * @return self
     */
    public function setUnchanged(?int $unchanged): self
    {
        $this->initialized['unchanged'] = true;
        $this->unchanged = $unchanged;
        return $this;
    }
    /**
     * Always 0: a key has nothing to update
     *
     * @return int|null
     */
    public function getUpdated(): ?int
    {
        return $this->updated;
    }
    /**
     * Always 0: a key has nothing to update
     *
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