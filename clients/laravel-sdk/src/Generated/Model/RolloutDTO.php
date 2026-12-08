<?php

namespace FlowCatalyst\Generated\Model;

class RolloutDTO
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
     * @var string|null
     */
    protected $bucketBy;
    /**
     * @var int|null
     */
    protected $percent;
    /**
     * @return string|null
     */
    public function getBucketBy(): ?string
    {
        return $this->bucketBy;
    }
    /**
     * @param string|null $bucketBy
     *
     * @return self
     */
    public function setBucketBy(?string $bucketBy): self
    {
        $this->initialized['bucketBy'] = true;
        $this->bucketBy = $bucketBy;
        return $this;
    }
    /**
     * @return int|null
     */
    public function getPercent(): ?int
    {
        return $this->percent;
    }
    /**
     * @param int|null $percent
     *
     * @return self
     */
    public function setPercent(?int $percent): self
    {
        $this->initialized['percent'] = true;
        $this->percent = $percent;
        return $this;
    }
}