<?php

namespace FlowCatalyst\Generated\Model;

class FlagDetailResponse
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
     * @var list<ClientOverrideResponse>|null
     */
    protected $clientOverrides;
    /**
     * @var mixed|null
     */
    protected $codeDefault;
    /**
     * @var \DateTime|null
     */
    protected $createdAt;
    /**
     * @var mixed|null
     */
    protected $defaultOverride;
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
    protected $id;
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
     * @var bool|null
     */
    protected $pastReview;
    /**
     * @var string|null
     */
    protected $reviewAfter;
    /**
     * @var list<RuleDTO>|null
     */
    protected $rules;
    /**
     * @var string|null
     */
    protected $salt;
    /**
     * @var \DateTime|null
     */
    protected $updatedAt;
    /**
     * @var string|null
     */
    protected $valueType;
    /**
     * @var int|null
     */
    protected $version;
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
     * @return list<ClientOverrideResponse>|null
     */
    public function getClientOverrides(): ?array
    {
        return $this->clientOverrides;
    }
    /**
     * @param list<ClientOverrideResponse>|null $clientOverrides
     *
     * @return self
     */
    public function setClientOverrides(?array $clientOverrides): self
    {
        $this->initialized['clientOverrides'] = true;
        $this->clientOverrides = $clientOverrides;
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
     * @return \DateTime|null
     */
    public function getCreatedAt(): ?\DateTime
    {
        return $this->createdAt;
    }
    /**
     * @param \DateTime|null $createdAt
     *
     * @return self
     */
    public function setCreatedAt(?\DateTime $createdAt): self
    {
        $this->initialized['createdAt'] = true;
        $this->createdAt = $createdAt;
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
    public function getId(): ?string
    {
        return $this->id;
    }
    /**
     * @param string|null $id
     *
     * @return self
     */
    public function setId(?string $id): self
    {
        $this->initialized['id'] = true;
        $this->id = $id;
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
     * @return bool|null
     */
    public function getPastReview(): ?bool
    {
        return $this->pastReview;
    }
    /**
     * @param bool|null $pastReview
     *
     * @return self
     */
    public function setPastReview(?bool $pastReview): self
    {
        $this->initialized['pastReview'] = true;
        $this->pastReview = $pastReview;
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
     * @return list<RuleDTO>|null
     */
    public function getRules(): ?array
    {
        return $this->rules;
    }
    /**
     * @param list<RuleDTO>|null $rules
     *
     * @return self
     */
    public function setRules(?array $rules): self
    {
        $this->initialized['rules'] = true;
        $this->rules = $rules;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getSalt(): ?string
    {
        return $this->salt;
    }
    /**
     * @param string|null $salt
     *
     * @return self
     */
    public function setSalt(?string $salt): self
    {
        $this->initialized['salt'] = true;
        $this->salt = $salt;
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
    /**
     * @return int|null
     */
    public function getVersion(): ?int
    {
        return $this->version;
    }
    /**
     * @param int|null $version
     *
     * @return self
     */
    public function setVersion(?int $version): self
    {
        $this->initialized['version'] = true;
        $this->version = $version;
        return $this;
    }
}