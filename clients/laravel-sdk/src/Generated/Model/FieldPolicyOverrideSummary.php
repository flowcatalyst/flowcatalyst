<?php

namespace FlowCatalyst\Generated\Model;

class FieldPolicyOverrideSummary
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
    protected $appCode;
    /**
     * @var string|null
     */
    protected $applicationId;
    /**
     * @var FieldPolicyOverrideValues|null
     */
    protected $overrides;
    /**
     * Members it overrides that do not apply: locked by the client, or the application is not active and enabled for the client
     *
     * @var list<string>|null
     */
    protected $overruled;
    /**
     * @var \DateTime|null
     */
    protected $updatedAt;
    /**
     * @var string|null
     */
    protected $updatedBy;
    /**
     * @return string|null
     */
    public function getAppCode(): ?string
    {
        return $this->appCode;
    }
    /**
     * @param string|null $appCode
     *
     * @return self
     */
    public function setAppCode(?string $appCode): self
    {
        $this->initialized['appCode'] = true;
        $this->appCode = $appCode;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getApplicationId(): ?string
    {
        return $this->applicationId;
    }
    /**
     * @param string|null $applicationId
     *
     * @return self
     */
    public function setApplicationId(?string $applicationId): self
    {
        $this->initialized['applicationId'] = true;
        $this->applicationId = $applicationId;
        return $this;
    }
    /**
     * @return FieldPolicyOverrideValues|null
     */
    public function getOverrides(): ?FieldPolicyOverrideValues
    {
        return $this->overrides;
    }
    /**
     * @param FieldPolicyOverrideValues|null $overrides
     *
     * @return self
     */
    public function setOverrides(?FieldPolicyOverrideValues $overrides): self
    {
        $this->initialized['overrides'] = true;
        $this->overrides = $overrides;
        return $this;
    }
    /**
     * Members it overrides that do not apply: locked by the client, or the application is not active and enabled for the client
     *
     * @return list<string>|null
     */
    public function getOverruled(): ?array
    {
        return $this->overruled;
    }
    /**
     * Members it overrides that do not apply: locked by the client, or the application is not active and enabled for the client
     *
     * @param list<string>|null $overruled
     *
     * @return self
     */
    public function setOverruled(?array $overruled): self
    {
        $this->initialized['overruled'] = true;
        $this->overruled = $overruled;
        return $this;
    }
    /**
     * @return \DateTime|null
     */
    public function getUpdatedAt(): ?\DateTime
    {
        return $this->updatedAt;
    }
    /**
     * @param \DateTime|null $updatedAt
     *
     * @return self
     */
    public function setUpdatedAt(?\DateTime $updatedAt): self
    {
        $this->initialized['updatedAt'] = true;
        $this->updatedAt = $updatedAt;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getUpdatedBy(): ?string
    {
        return $this->updatedBy;
    }
    /**
     * @param string|null $updatedBy
     *
     * @return self
     */
    public function setUpdatedBy(?string $updatedBy): self
    {
        $this->initialized['updatedBy'] = true;
        $this->updatedBy = $updatedBy;
        return $this;
    }
}