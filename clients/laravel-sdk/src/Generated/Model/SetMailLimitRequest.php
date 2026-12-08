<?php

namespace FlowCatalyst\Generated\Model;

use FlowCatalyst\Generated\Runtime\AdditionalAndPatternProperties;
use FlowCatalyst\Generated\Runtime\AdditionalPropertiesInterface;
class SetMailLimitRequest implements AdditionalPropertiesInterface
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
     * DROP (the default) or HOLD until the window allows it
     *
     * @var string|null
     */
    protected $action;
    /**
     * APPLICATION and SUBDOMAIN
     *
     * @var string|null
     */
    protected $applicationCode;
    /**
     * The client's id or identifier; absent: every client, each counted on its own
     *
     * @var string|null
     */
    protected $clientId;
    /**
     * @var string|null
     */
    protected $level;
    /**
     * @var int|null
     */
    protected $perDay;
    /**
     * @var int|null
     */
    protected $perHour;
    /**
     * @var int|null
     */
    protected $perMonth;
    /**
     * SUBDOMAIN
     *
     * @var string|null
     */
    protected $subdomain;
    /**
     * TYPE
     *
     * @var string|null
     */
    protected $typeCode;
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
     * DROP (the default) or HOLD until the window allows it
     *
     * @return string|null
     */
    public function getAction(): ?string
    {
        return $this->action;
    }
    /**
     * DROP (the default) or HOLD until the window allows it
     *
     * @param string|null $action
     *
     * @return self
     */
    public function setAction(?string $action): self
    {
        $this->initialized['action'] = true;
        $this->action = $action;
        return $this;
    }
    /**
     * APPLICATION and SUBDOMAIN
     *
     * @return string|null
     */
    public function getApplicationCode(): ?string
    {
        return $this->applicationCode;
    }
    /**
     * APPLICATION and SUBDOMAIN
     *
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
     * The client's id or identifier; absent: every client, each counted on its own
     *
     * @return string|null
     */
    public function getClientId(): ?string
    {
        return $this->clientId;
    }
    /**
     * The client's id or identifier; absent: every client, each counted on its own
     *
     * @param string|null $clientId
     *
     * @return self
     */
    public function setClientId(?string $clientId): self
    {
        $this->initialized['clientId'] = true;
        $this->clientId = $clientId;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getLevel(): ?string
    {
        return $this->level;
    }
    /**
     * @param string|null $level
     *
     * @return self
     */
    public function setLevel(?string $level): self
    {
        $this->initialized['level'] = true;
        $this->level = $level;
        return $this;
    }
    /**
     * @return int|null
     */
    public function getPerDay(): ?int
    {
        return $this->perDay;
    }
    /**
     * @param int|null $perDay
     *
     * @return self
     */
    public function setPerDay(?int $perDay): self
    {
        $this->initialized['perDay'] = true;
        $this->perDay = $perDay;
        return $this;
    }
    /**
     * @return int|null
     */
    public function getPerHour(): ?int
    {
        return $this->perHour;
    }
    /**
     * @param int|null $perHour
     *
     * @return self
     */
    public function setPerHour(?int $perHour): self
    {
        $this->initialized['perHour'] = true;
        $this->perHour = $perHour;
        return $this;
    }
    /**
     * @return int|null
     */
    public function getPerMonth(): ?int
    {
        return $this->perMonth;
    }
    /**
     * @param int|null $perMonth
     *
     * @return self
     */
    public function setPerMonth(?int $perMonth): self
    {
        $this->initialized['perMonth'] = true;
        $this->perMonth = $perMonth;
        return $this;
    }
    /**
     * SUBDOMAIN
     *
     * @return string|null
     */
    public function getSubdomain(): ?string
    {
        return $this->subdomain;
    }
    /**
     * SUBDOMAIN
     *
     * @param string|null $subdomain
     *
     * @return self
     */
    public function setSubdomain(?string $subdomain): self
    {
        $this->initialized['subdomain'] = true;
        $this->subdomain = $subdomain;
        return $this;
    }
    /**
     * TYPE
     *
     * @return string|null
     */
    public function getTypeCode(): ?string
    {
        return $this->typeCode;
    }
    /**
     * TYPE
     *
     * @param string|null $typeCode
     *
     * @return self
     */
    public function setTypeCode(?string $typeCode): self
    {
        $this->initialized['typeCode'] = true;
        $this->typeCode = $typeCode;
        return $this;
    }
    public function definedProperties(): array
    {
        return ['dollarSchema' => ['$schema', 'getDollarSchema', 'setDollarSchema'], 'action' => ['action', 'getAction', 'setAction'], 'applicationCode' => ['applicationCode', 'getApplicationCode', 'setApplicationCode'], 'clientId' => ['clientId', 'getClientId', 'setClientId'], 'level' => ['level', 'getLevel', 'setLevel'], 'perDay' => ['perDay', 'getPerDay', 'setPerDay'], 'perHour' => ['perHour', 'getPerHour', 'setPerHour'], 'perMonth' => ['perMonth', 'getPerMonth', 'setPerMonth'], 'subdomain' => ['subdomain', 'getSubdomain', 'setSubdomain'], 'typeCode' => ['typeCode', 'getTypeCode', 'setTypeCode']];
    }
}