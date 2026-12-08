<?php

namespace FlowCatalyst\Generated\Model;

class Snapshot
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
    protected $application;
    /**
     * @var list<SnapshotFlagState>|null
     */
    protected $flags;
    /**
     * @var string|null
     */
    protected $revision;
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
    public function getApplication(): ?string
    {
        return $this->application;
    }
    /**
     * @param string|null $application
     *
     * @return self
     */
    public function setApplication(?string $application): self
    {
        $this->initialized['application'] = true;
        $this->application = $application;
        return $this;
    }
    /**
     * @return list<SnapshotFlagState>|null
     */
    public function getFlags(): ?array
    {
        return $this->flags;
    }
    /**
     * @param list<SnapshotFlagState>|null $flags
     *
     * @return self
     */
    public function setFlags(?array $flags): self
    {
        $this->initialized['flags'] = true;
        $this->flags = $flags;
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
}