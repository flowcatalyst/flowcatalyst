<?php

namespace FlowCatalyst\Generated\Model;

use FlowCatalyst\Generated\Runtime\AdditionalAndPatternProperties;
use FlowCatalyst\Generated\Runtime\AdditionalPropertiesInterface;
class PauseMailRequest implements AdditionalPropertiesInterface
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
     * The application (or give typeCode)
     *
     * @var string|null
     */
    protected $applicationCode;
    /**
     * Only this client (its id or identifier)
     *
     * @var string|null
     */
    protected $clientId;
    /**
     * Pause only this type (the application receives platform:mail:type:paused)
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
     * The application (or give typeCode)
     *
     * @return string|null
     */
    public function getApplicationCode(): ?string
    {
        return $this->applicationCode;
    }
    /**
     * The application (or give typeCode)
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
     * Only this client (its id or identifier)
     *
     * @return string|null
     */
    public function getClientId(): ?string
    {
        return $this->clientId;
    }
    /**
     * Only this client (its id or identifier)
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
     * Pause only this type (the application receives platform:mail:type:paused)
     *
     * @return string|null
     */
    public function getTypeCode(): ?string
    {
        return $this->typeCode;
    }
    /**
     * Pause only this type (the application receives platform:mail:type:paused)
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
        return ['dollarSchema' => ['$schema', 'getDollarSchema', 'setDollarSchema'], 'applicationCode' => ['applicationCode', 'getApplicationCode', 'setApplicationCode'], 'clientId' => ['clientId', 'getClientId', 'setClientId'], 'typeCode' => ['typeCode', 'getTypeCode', 'setTypeCode']];
    }
}