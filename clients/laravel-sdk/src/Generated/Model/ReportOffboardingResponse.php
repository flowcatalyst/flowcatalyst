<?php

namespace FlowCatalyst\Generated\Model;

class ReportOffboardingResponse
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
     * When the platform recorded the report; a repeat answers the first
     *
     * @var \DateTime|null
     */
    protected $reportedAt;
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
     * When the platform recorded the report; a repeat answers the first
     *
     * @return \DateTime|null
     */
    public function getReportedAt(): ?\DateTime
    {
        return $this->reportedAt;
    }
    /**
     * When the platform recorded the report; a repeat answers the first
     *
     * @param \DateTime|null $reportedAt
     *
     * @return self
     */
    public function setReportedAt(?\DateTime $reportedAt): self
    {
        $this->initialized['reportedAt'] = true;
        $this->reportedAt = $reportedAt;
        return $this;
    }
}