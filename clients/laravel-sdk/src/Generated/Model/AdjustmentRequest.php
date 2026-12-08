<?php

namespace FlowCatalyst\Generated\Model;

use FlowCatalyst\Generated\Runtime\AdditionalAndPatternProperties;
use FlowCatalyst\Generated\Runtime\AdditionalPropertiesInterface;
class AdjustmentRequest implements AdditionalPropertiesInterface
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
     * The client's id or identifier
     *
     * @var string|null
     */
    protected $clientId;
    /**
     * The month corrected, YYYY-MM; the adjustment lands on its statement while that is open, else on the current month's
     *
     * @var string|null
     */
    protected $forPeriod;
    /**
     * The meter's code
     *
     * @var string|null
     */
    protected $meter;
    /**
     * Non-zero, at most 1000000000000 either way; negative takes usage off
     *
     * @var int|null
     */
    protected $quantity;
    /**
     * 1 to 500 characters
     *
     * @var string|null
     */
    protected $reason;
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
     * The client's id or identifier
     *
     * @return string|null
     */
    public function getClientId(): ?string
    {
        return $this->clientId;
    }
    /**
     * The client's id or identifier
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
     * The month corrected, YYYY-MM; the adjustment lands on its statement while that is open, else on the current month's
     *
     * @return string|null
     */
    public function getForPeriod(): ?string
    {
        return $this->forPeriod;
    }
    /**
     * The month corrected, YYYY-MM; the adjustment lands on its statement while that is open, else on the current month's
     *
     * @param string|null $forPeriod
     *
     * @return self
     */
    public function setForPeriod(?string $forPeriod): self
    {
        $this->initialized['forPeriod'] = true;
        $this->forPeriod = $forPeriod;
        return $this;
    }
    /**
     * The meter's code
     *
     * @return string|null
     */
    public function getMeter(): ?string
    {
        return $this->meter;
    }
    /**
     * The meter's code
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
     * Non-zero, at most 1000000000000 either way; negative takes usage off
     *
     * @return int|null
     */
    public function getQuantity(): ?int
    {
        return $this->quantity;
    }
    /**
     * Non-zero, at most 1000000000000 either way; negative takes usage off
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
    /**
     * 1 to 500 characters
     *
     * @return string|null
     */
    public function getReason(): ?string
    {
        return $this->reason;
    }
    /**
     * 1 to 500 characters
     *
     * @param string|null $reason
     *
     * @return self
     */
    public function setReason(?string $reason): self
    {
        $this->initialized['reason'] = true;
        $this->reason = $reason;
        return $this;
    }
    public function definedProperties(): array
    {
        return ['dollarSchema' => ['$schema', 'getDollarSchema', 'setDollarSchema'], 'clientId' => ['clientId', 'getClientId', 'setClientId'], 'forPeriod' => ['forPeriod', 'getForPeriod', 'setForPeriod'], 'meter' => ['meter', 'getMeter', 'setMeter'], 'quantity' => ['quantity', 'getQuantity', 'setQuantity'], 'reason' => ['reason', 'getReason', 'setReason']];
    }
}