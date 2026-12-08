<?php

namespace FlowCatalyst\Generated\Model;

class ClaimOffboardingResponse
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
     * With ACCEPTED: when it was first claimed
     *
     * @var \DateTime|null
     */
    protected $claimedAt;
    /**
     * ACCEPTED: purge; CANCELLED: the operator cancelled it, do not purge; UNKNOWN: no such offboarding of this application
     *
     * @var string|null
     */
    protected $result;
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
     * With ACCEPTED: when it was first claimed
     *
     * @return \DateTime|null
     */
    public function getClaimedAt(): ?\DateTime
    {
        return $this->claimedAt;
    }
    /**
     * With ACCEPTED: when it was first claimed
     *
     * @param \DateTime|null $claimedAt
     *
     * @return self
     */
    public function setClaimedAt(?\DateTime $claimedAt): self
    {
        $this->initialized['claimedAt'] = true;
        $this->claimedAt = $claimedAt;
        return $this;
    }
    /**
     * ACCEPTED: purge; CANCELLED: the operator cancelled it, do not purge; UNKNOWN: no such offboarding of this application
     *
     * @return string|null
     */
    public function getResult(): ?string
    {
        return $this->result;
    }
    /**
     * ACCEPTED: purge; CANCELLED: the operator cancelled it, do not purge; UNKNOWN: no such offboarding of this application
     *
     * @param string|null $result
     *
     * @return self
     */
    public function setResult(?string $result): self
    {
        $this->initialized['result'] = true;
        $this->result = $result;
        return $this;
    }
}