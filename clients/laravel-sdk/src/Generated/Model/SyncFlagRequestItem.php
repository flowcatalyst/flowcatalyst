<?php

namespace FlowCatalyst\Generated\Model;

class SyncFlagRequestItem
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
     * @var mixed|null
     */
    protected $defaultValue;
    /**
     * @var string|null
     */
    protected $description;
    /**
     * @var bool|null
     */
    protected $exposeToClient;
    /**
     * @var string|null
     */
    protected $governance;
    /**
     * @var string|null
     */
    protected $key;
    /**
     * @var string|null
     */
    protected $lifecycle;
    /**
     * @var string|null
     */
    protected $reviewAfter;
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
     * @return mixed
     */
    public function getDefaultValue()
    {
        return $this->defaultValue;
    }
    /**
     * @param mixed $defaultValue
     *
     * @return self
     */
    public function setDefaultValue($defaultValue): self
    {
        $this->initialized['defaultValue'] = true;
        $this->defaultValue = $defaultValue;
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
     * @return bool|null
     */
    public function getExposeToClient(): ?bool
    {
        return $this->exposeToClient;
    }
    /**
     * @param bool|null $exposeToClient
     *
     * @return self
     */
    public function setExposeToClient(?bool $exposeToClient): self
    {
        $this->initialized['exposeToClient'] = true;
        $this->exposeToClient = $exposeToClient;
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
     * @return string|null
     */
    public function getReviewAfter(): ?string
    {
        return $this->reviewAfter;
    }
    /**
     * @param string|null $reviewAfter
     *
     * @return self
     */
    public function setReviewAfter(?string $reviewAfter): self
    {
        $this->initialized['reviewAfter'] = true;
        $this->reviewAfter = $reviewAfter;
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