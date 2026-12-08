<?php

namespace FlowCatalyst\Generated\Model;

use FlowCatalyst\Generated\Runtime\AdditionalAndPatternProperties;
use FlowCatalyst\Generated\Runtime\AdditionalPropertiesInterface;
class CheckRequest implements AdditionalPropertiesInterface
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
     * The client's identifier (or its clt_ id)
     *
     * @var string|null
     */
    protected $clientCode;
    /**
     * A synced meter of the caller's application
     *
     * @var string|null
     */
    protected $meter;
    /**
     * What the work would use, 1 to 1000000000000
     *
     * @var int|null
     */
    protected $quantity;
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
     * The client's identifier (or its clt_ id)
     *
     * @return string|null
     */
    public function getClientCode(): ?string
    {
        return $this->clientCode;
    }
    /**
     * The client's identifier (or its clt_ id)
     *
     * @param string|null $clientCode
     *
     * @return self
     */
    public function setClientCode(?string $clientCode): self
    {
        $this->initialized['clientCode'] = true;
        $this->clientCode = $clientCode;
        return $this;
    }
    /**
     * A synced meter of the caller's application
     *
     * @return string|null
     */
    public function getMeter(): ?string
    {
        return $this->meter;
    }
    /**
     * A synced meter of the caller's application
     *
     * @param string|null $meter
     *
     * @return self
     */
    public function setMeter(?string $meter): self
    {
        $this->initialized['meter'] = true;
        $this->meter = $meter;
        return $this;
    }
    /**
     * What the work would use, 1 to 1000000000000
     *
     * @return int|null
     */
    public function getQuantity(): ?int
    {
        return $this->quantity;
    }
    /**
     * What the work would use, 1 to 1000000000000
     *
     * @param int|null $quantity
     *
     * @return self
     */
    public function setQuantity(?int $quantity): self
    {
        $this->initialized['quantity'] = true;
        $this->quantity = $quantity;
        return $this;
    }
    public function definedProperties(): array
    {
        return ['dollarSchema' => ['$schema', 'getDollarSchema', 'setDollarSchema'], 'clientCode' => ['clientCode', 'getClientCode', 'setClientCode'], 'meter' => ['meter', 'getMeter', 'setMeter'], 'quantity' => ['quantity', 'getQuantity', 'setQuantity']];
    }
}