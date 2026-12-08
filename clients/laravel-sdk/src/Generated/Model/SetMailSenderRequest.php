<?php

namespace FlowCatalyst\Generated\Model;

use FlowCatalyst\Generated\Runtime\AdditionalAndPatternProperties;
use FlowCatalyst\Generated\Runtime\AdditionalPropertiesInterface;
class SetMailSenderRequest implements AdditionalPropertiesInterface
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
     * @var string|null
     */
    protected $applicationCode;
    /**
     * The client (id or identifier); absent: the platform sender, on a platform domain
     *
     * @var string|null
     */
    protected $clientId;
    /**
     * [a-z][a-z0-9-]*; default is the default sender
     *
     * @var string|null
     */
    protected $code;
    /**
     * @var string|null
     */
    protected $displayName;
    /**
     * @var string|null
     */
    protected $domainId;
    /**
     * @var string|null
     */
    protected $localPart;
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
     * The client (id or identifier); absent: the platform sender, on a platform domain
     *
     * @return string|null
     */
    public function getClientId(): ?string
    {
        return $this->clientId;
    }
    /**
     * The client (id or identifier); absent: the platform sender, on a platform domain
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
     * [a-z][a-z0-9-]*; default is the default sender
     *
     * @return string|null
     */
    public function getCode(): ?string
    {
        return $this->code;
    }
    /**
     * [a-z][a-z0-9-]*; default is the default sender
     *
     * @param string|null $code
     *
     * @return self
     */
    public function setCode(?string $code): self
    {
        $this->initialized['code'] = true;
        $this->code = $code;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getDisplayName(): ?string
    {
        return $this->displayName;
    }
    /**
     * @param string|null $displayName
     *
     * @return self
     */
    public function setDisplayName(?string $displayName): self
    {
        $this->initialized['displayName'] = true;
        $this->displayName = $displayName;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getDomainId(): ?string
    {
        return $this->domainId;
    }
    /**
     * @param string|null $domainId
     *
     * @return self
     */
    public function setDomainId(?string $domainId): self
    {
        $this->initialized['domainId'] = true;
        $this->domainId = $domainId;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getLocalPart(): ?string
    {
        return $this->localPart;
    }
    /**
     * @param string|null $localPart
     *
     * @return self
     */
    public function setLocalPart(?string $localPart): self
    {
        $this->initialized['localPart'] = true;
        $this->localPart = $localPart;
        return $this;
    }
    public function definedProperties(): array
    {
        return ['dollarSchema' => ['$schema', 'getDollarSchema', 'setDollarSchema'], 'applicationCode' => ['applicationCode', 'getApplicationCode', 'setApplicationCode'], 'clientId' => ['clientId', 'getClientId', 'setClientId'], 'code' => ['code', 'getCode', 'setCode'], 'displayName' => ['displayName', 'getDisplayName', 'setDisplayName'], 'domainId' => ['domainId', 'getDomainId', 'setDomainId'], 'localPart' => ['localPart', 'getLocalPart', 'setLocalPart']];
    }
}