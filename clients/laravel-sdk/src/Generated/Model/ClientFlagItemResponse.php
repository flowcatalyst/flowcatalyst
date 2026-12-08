<?php

namespace FlowCatalyst\Generated\Model;

class ClientFlagItemResponse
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
     * @var list<string>|null
     */
    protected $allowedValues;
    /**
     * @var string|null
     */
    protected $applicationCode;
    /**
     * @var string|null
     */
    protected $applicationId;
    /**
     * @var mixed|null
     */
    protected $codeDefault;
    /**
     * @var mixed|null
     */
    protected $defaultOverride;
    /**
     * @var string|null
     */
    protected $description;
    /**
     * @var string|null
     */
    protected $effectiveReason;
    /**
     * @var mixed|null
     */
    protected $effectiveValue;
    /**
     * @var string|null
     */
    protected $governance;
    /**
     * @var bool|null
     */
    protected $inCode;
    /**
     * @var string|null
     */
    protected $key;
    /**
     * @var bool|null
     */
    protected $killed;
    /**
     * @var string|null
     */
    protected $lifecycle;
    /**
     * @var ClientOverrideResponse|null
     */
    protected $override;
    /**
     * @var string|null
     */
    protected $valueType;
    /**
     * @return list<string>|null
     */
    public function getAllowedValues(): ?array
    {
        return $this->allowedValues;
    }
    /**
     * @param list<string>|null $allowedValues
     *
     * @return self
     */
    public function setAllowedValues(?array $allowedValues): self
    {
        $this->initialized['allowedValues'] = true;
        $this->allowedValues = $allowedValues;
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
     * @return mixed
     */
    public function getCodeDefault()
    {
        return $this->codeDefault;
    }
    /**
     * @param mixed $codeDefault
     *
     * @return self
     */
    public function setCodeDefault($codeDefault): self
    {
        $this->initialized['codeDefault'] = true;
        $this->codeDefault = $codeDefault;
        return $this;
    }
    /**
     * @return mixed
     */
    public function getDefaultOverride()
    {
        return $this->defaultOverride;
    }
    /**
     * @param mixed $defaultOverride
     *
     * @return self
     */
    public function setDefaultOverride($defaultOverride): self
    {
        $this->initialized['defaultOverride'] = true;
        $this->defaultOverride = $defaultOverride;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getDescription(): ?string
    {
        return $this->description;
    }
    /**
     * @param string|null $description
     *
     * @return self
     */
    public function setDescription(?string $description): self
    {
        $this->initialized['description'] = true;
        $this->description = $description;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getEffectiveReason(): ?string
    {
        return $this->effectiveReason;
    }
    /**
     * @param string|null $effectiveReason
     *
     * @return self
     */
    public function setEffectiveReason(?string $effectiveReason): self
    {
        $this->initialized['effectiveReason'] = true;
        $this->effectiveReason = $effectiveReason;
        return $this;
    }
    /**
     * @return mixed
     */
    public function getEffectiveValue()
    {
        return $this->effectiveValue;
    }
    /**
     * @param mixed $effectiveValue
     *
     * @return self
     */
    public function setEffectiveValue($effectiveValue): self
    {
        $this->initialized['effectiveValue'] = true;
        $this->effectiveValue = $effectiveValue;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getGovernance(): ?string
    {
        return $this->governance;
    }
    /**
     * @param string|null $governance
     *
     * @return self
     */
    public function setGovernance(?string $governance): self
    {
        $this->initialized['governance'] = true;
        $this->governance = $governance;
        return $this;
    }
    /**
     * @return bool|null
     */
    public function getInCode(): ?bool
    {
        return $this->inCode;
    }
    /**
     * @param bool|null $inCode
     *
     * @return self
     */
    public function setInCode(?bool $inCode): self
    {
        $this->initialized['inCode'] = true;
        $this->inCode = $inCode;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getKey(): ?string
    {
        return $this->key;
    }
    /**
     * @param string|null $key
     *
     * @return self
     */
    public function setKey(?string $key): self
    {
        $this->initialized['key'] = true;
        $this->key = $key;
        return $this;
    }
    /**
     * @return bool|null
     */
    public function getKilled(): ?bool
    {
        return $this->killed;
    }
    /**
     * @param bool|null $killed
     *
     * @return self
     */
    public function setKilled(?bool $killed): self
    {
        $this->initialized['killed'] = true;
        $this->killed = $killed;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getLifecycle(): ?string
    {
        return $this->lifecycle;
    }
    /**
     * @param string|null $lifecycle
     *
     * @return self
     */
    public function setLifecycle(?string $lifecycle): self
    {
        $this->initialized['lifecycle'] = true;
        $this->lifecycle = $lifecycle;
        return $this;
    }
    /**
     * @return ClientOverrideResponse|null
     */
    public function getOverride(): ?ClientOverrideResponse
    {
        return $this->override;
    }
    /**
     * @param ClientOverrideResponse|null $override
     *
     * @return self
     */
    public function setOverride(?ClientOverrideResponse $override): self
    {
        $this->initialized['override'] = true;
        $this->override = $override;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getValueType(): ?string
    {
        return $this->valueType;
    }
    /**
     * @param string|null $valueType
     *
     * @return self
     */
    public function setValueType(?string $valueType): self
    {
        $this->initialized['valueType'] = true;
        $this->valueType = $valueType;
        return $this;
    }
}