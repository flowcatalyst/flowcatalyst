<?php

namespace FlowCatalyst\Generated\Model;

use FlowCatalyst\Generated\Runtime\AdditionalAndPatternProperties;
use FlowCatalyst\Generated\Runtime\AdditionalPropertiesInterface;
class AnnounceOffboardingRequest implements AdditionalPropertiesInterface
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
     * Every application enabled for the client now, one offboarding each
     *
     * @var bool|null
     */
    protected $allApplications;
    /**
     * The applications to offboard the client from; each must be enabled for it
     *
     * @var list<string>|null
     */
    protected $applicationIds;
    /**
     * By when the applications must have destroyed the client's data; at least the minimum notice ahead
     *
     * @var \DateTime|null
     */
    protected $offboardDate;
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
     * Every application enabled for the client now, one offboarding each
     *
     * @return bool|null
     */
    public function getAllApplications(): ?bool
    {
        return $this->allApplications;
    }
    /**
     * Every application enabled for the client now, one offboarding each
     *
     * @param bool|null $allApplications
     *
     * @return self
     */
    public function setAllApplications(?bool $allApplications): self
    {
        $this->initialized['allApplications'] = true;
        $this->allApplications = $allApplications;
        return $this;
    }
    /**
     * The applications to offboard the client from; each must be enabled for it
     *
     * @return list<string>|null
     */
    public function getApplicationIds(): ?array
    {
        return $this->applicationIds;
    }
    /**
     * The applications to offboard the client from; each must be enabled for it
     *
     * @param list<string>|null $applicationIds
     *
     * @return self
     */
    public function setApplicationIds(?array $applicationIds): self
    {
        $this->initialized['applicationIds'] = true;
        $this->applicationIds = $applicationIds;
        return $this;
    }
    /**
     * By when the applications must have destroyed the client's data; at least the minimum notice ahead
     *
     * @return \DateTime|null
     */
    public function getOffboardDate(): ?\DateTime
    {
        return $this->offboardDate;
    }
    /**
     * By when the applications must have destroyed the client's data; at least the minimum notice ahead
     *
     * @param \DateTime|null $offboardDate
     *
     * @return self
     */
    public function setOffboardDate(?\DateTime $offboardDate): self
    {
        $this->initialized['offboardDate'] = true;
        $this->offboardDate = $offboardDate;
        return $this;
    }
    public function definedProperties(): array
    {
        return ['dollarSchema' => ['$schema', 'getDollarSchema', 'setDollarSchema'], 'allApplications' => ['allApplications', 'getAllApplications', 'setAllApplications'], 'applicationIds' => ['applicationIds', 'getApplicationIds', 'setApplicationIds'], 'offboardDate' => ['offboardDate', 'getOffboardDate', 'setOffboardDate']];
    }
}