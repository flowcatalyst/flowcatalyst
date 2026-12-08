<?php

namespace FlowCatalyst\Generated\Model;

class MetersResponse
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
     * @var list<MeterResponse>|null
     */
    protected $meters;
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
     * @return list<MeterResponse>|null
     */
    public function getMeters(): ?array
    {
        return $this->meters;
    }
    /**
     * @param list<MeterResponse>|null $meters
     *
     * @return self
     */
    public function setMeters(?array $meters): self
    {
        $this->initialized['meters'] = true;
        $this->meters = $meters;
        return $this;
    }
}