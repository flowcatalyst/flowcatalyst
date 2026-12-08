<?php

namespace FlowCatalyst\Generated\Model;

class StatementLineResponse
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
     * The sum of the adjustments landed on this statement, apart from quantity
     *
     * @var int|null
     */
    protected $adjustmentQuantity;
    /**
     * @var int|null
     */
    protected $adjustments;
    /**
     * @var string|null
     */
    protected $applicationCode;
    /**
     * @var int|null
     */
    protected $entries;
    /**
     * @var int|null
     */
    protected $lateEntries;
    /**
     * The part of quantity that arrived late (it happened in an earlier, closed month, or too far ahead)
     *
     * @var int|null
     */
    protected $lateQuantity;
    /**
     * @var string|null
     */
    protected $meter;
    /**
     * @var string|null
     */
    protected $meterName;
    /**
     * Counted in the month, late entries included
     *
     * @var int|null
     */
    protected $quantity;
    /**
     * @var string|null
     */
    protected $subdomain;
    /**
     * @var string|null
     */
    protected $unit;
    /**
     * The sum of the adjustments landed on this statement, apart from quantity
     *
     * @return int|null
     */
    public function getAdjustmentQuantity(): ?int
    {
        return $this->adjustmentQuantity;
    }
    /**
     * The sum of the adjustments landed on this statement, apart from quantity
     *
     * @param int|null $adjustmentQuantity
     *
     * @return self
     */
    public function setAdjustmentQuantity(?int $adjustmentQuantity): self
    {
        $this->initialized['adjustmentQuantity'] = true;
        $this->adjustmentQuantity = $adjustmentQuantity;
        return $this;
    }
    /**
     * @return int|null
     */
    public function getAdjustments(): ?int
    {
        return $this->adjustments;
    }
    /**
     * @param int|null $adjustments
     *
     * @return self
     */
    public function setAdjustments(?int $adjustments): self
    {
        $this->initialized['adjustments'] = true;
        $this->adjustments = $adjustments;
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
     * @return int|null
     */
    public function getEntries(): ?int
    {
        return $this->entries;
    }
    /**
     * @param int|null $entries
     *
     * @return self
     */
    public function setEntries(?int $entries): self
    {
        $this->initialized['entries'] = true;
        $this->entries = $entries;
        return $this;
    }
    /**
     * @return int|null
     */
    public function getLateEntries(): ?int
    {
        return $this->lateEntries;
    }
    /**
     * @param int|null $lateEntries
     *
     * @return self
     */
    public function setLateEntries(?int $lateEntries): self
    {
        $this->initialized['lateEntries'] = true;
        $this->lateEntries = $lateEntries;
        return $this;
    }
    /**
     * The part of quantity that arrived late (it happened in an earlier, closed month, or too far ahead)
     *
     * @return int|null
     */
    public function getLateQuantity(): ?int
    {
        return $this->lateQuantity;
    }
    /**
     * The part of quantity that arrived late (it happened in an earlier, closed month, or too far ahead)
     *
     * @param int|null $lateQuantity
     *
     * @return self
     */
    public function setLateQuantity(?int $lateQuantity): self
    {
        $this->initialized['lateQuantity'] = true;
        $this->lateQuantity = $lateQuantity;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getMeter(): ?string
    {
        return $this->meter;
    }
    /**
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
     * @return string|null
     */
    public function getMeterName(): ?string
    {
        return $this->meterName;
    }
    /**
     * @param string|null $meterName
     *
     * @return self
     */
    public function setMeterName(?string $meterName): self
    {
        $this->initialized['meterName'] = true;
        $this->meterName = $meterName;
        return $this;
    }
    /**
     * Counted in the month, late entries included
     *
     * @return int|null
     */
    public function getQuantity(): ?int
    {
        return $this->quantity;
    }
    /**
     * Counted in the month, late entries included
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
     * @return string|null
     */
    public function getSubdomain(): ?string
    {
        return $this->subdomain;
    }
    /**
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
     * @return string|null
     */
    public function getUnit(): ?string
    {
        return $this->unit;
    }
    /**
     * @param string|null $unit
     *
     * @return self
     */
    public function setUnit(?string $unit): self
    {
        $this->initialized['unit'] = true;
        $this->unit = $unit;
        return $this;
    }
}