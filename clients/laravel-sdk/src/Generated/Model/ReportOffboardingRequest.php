<?php

namespace FlowCatalyst\Generated\Model;

use FlowCatalyst\Generated\Runtime\AdditionalAndPatternProperties;
use FlowCatalyst\Generated\Runtime\AdditionalPropertiesInterface;
class ReportOffboardingRequest implements AdditionalPropertiesInterface
{
    use AdditionalAndPatternProperties;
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
     * When the client's data key was destroyed; absent when the application held none
     *
     * @var \DateTime|null
     */
    protected $keyDestroyedAt;
    /**
     * After this no copy of the data remains (backups included)
     *
     * @var \DateTime|null
     */
    protected $noCopyAfter;
    /**
     * When the purge began
     *
     * @var \DateTime|null
     */
    protected $purgeStartedAt;
    /**
     * When the last of the client's rows was removed
     *
     * @var \DateTime|null
     */
    protected $purgedAt;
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
     * When the client's data key was destroyed; absent when the application held none
     *
     * @return \DateTime|null
     */
    public function getKeyDestroyedAt(): ?\DateTime
    {
        return $this->keyDestroyedAt;
    }
    /**
     * When the client's data key was destroyed; absent when the application held none
     *
     * @param \DateTime|null $keyDestroyedAt
     *
     * @return self
     */
    public function setKeyDestroyedAt(?\DateTime $keyDestroyedAt): self
    {
        $this->initialized['keyDestroyedAt'] = true;
        $this->keyDestroyedAt = $keyDestroyedAt;
        return $this;
    }
    /**
     * After this no copy of the data remains (backups included)
     *
     * @return \DateTime|null
     */
    public function getNoCopyAfter(): ?\DateTime
    {
        return $this->noCopyAfter;
    }
    /**
     * After this no copy of the data remains (backups included)
     *
     * @param \DateTime|null $noCopyAfter
     *
     * @return self
     */
    public function setNoCopyAfter(?\DateTime $noCopyAfter): self
    {
        $this->initialized['noCopyAfter'] = true;
        $this->noCopyAfter = $noCopyAfter;
        return $this;
    }
    /**
     * When the purge began
     *
     * @return \DateTime|null
     */
    public function getPurgeStartedAt(): ?\DateTime
    {
        return $this->purgeStartedAt;
    }
    /**
     * When the purge began
     *
     * @param \DateTime|null $purgeStartedAt
     *
     * @return self
     */
    public function setPurgeStartedAt(?\DateTime $purgeStartedAt): self
    {
        $this->initialized['purgeStartedAt'] = true;
        $this->purgeStartedAt = $purgeStartedAt;
        return $this;
    }
    /**
     * When the last of the client's rows was removed
     *
     * @return \DateTime|null
     */
    public function getPurgedAt(): ?\DateTime
    {
        return $this->purgedAt;
    }
    /**
     * When the last of the client's rows was removed
     *
     * @param \DateTime|null $purgedAt
     *
     * @return self
     */
    public function setPurgedAt(?\DateTime $purgedAt): self
    {
        $this->initialized['purgedAt'] = true;
        $this->purgedAt = $purgedAt;
        return $this;
    }
    public function definedProperties(): array
    {
        return ['dollarSchema' => ['$schema', 'getDollarSchema', 'setDollarSchema'], 'keyDestroyedAt' => ['keyDestroyedAt', 'getKeyDestroyedAt', 'setKeyDestroyedAt'], 'noCopyAfter' => ['noCopyAfter', 'getNoCopyAfter', 'setNoCopyAfter'], 'purgeStartedAt' => ['purgeStartedAt', 'getPurgeStartedAt', 'setPurgeStartedAt'], 'purgedAt' => ['purgedAt', 'getPurgedAt', 'setPurgedAt']];
    }
}