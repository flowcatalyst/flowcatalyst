<?php

namespace FlowCatalyst\Generated\Model;

class MailDeliveriesResponse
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
     * @var list<MailDeliveryResponse>|null
     */
    protected $deliveries;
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
     * @return list<MailDeliveryResponse>|null
     */
    public function getDeliveries(): ?array
    {
        return $this->deliveries;
    }
    /**
     * @param list<MailDeliveryResponse>|null $deliveries
     *
     * @return self
     */
    public function setDeliveries(?array $deliveries): self
    {
        $this->initialized['deliveries'] = true;
        $this->deliveries = $deliveries;
        return $this;
    }
}