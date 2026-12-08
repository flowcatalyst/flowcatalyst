<?php

namespace FlowCatalyst\Generated\Model;

class CheckResponse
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
     * @var string|null
     */
    protected $meter;
    /**
     * @var string|null
     */
    protected $outcome;
    /**
     * @var int|null
     */
    protected $quantity;
    /**
     * EXCEEDED: the window's quota
     *
     * @var int|null
     */
    protected $quota;
    /**
     * ALLOWED: quota - used - quantity in the tightest window
     *
     * @var int|null
     */
    protected $remaining;
    /**
     * EXCEEDED: what the client used in the window
     *
     * @var int|null
     */
    protected $used;
    /**
     * The UTC window the answer is about
     *
     * @var string|null
     */
    protected $window;
    /**
     * When the window ends: an EXCEEDED caller can retry then
     *
     * @var \DateTime|null
     */
    protected $windowEndsAt;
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
    public function getOutcome(): ?string
    {
        return $this->outcome;
    }
    /**
     * @param string|null $outcome
     *
     * @return self
     */
    public function setOutcome(?string $outcome): self
    {
        $this->initialized['outcome'] = true;
        $this->outcome = $outcome;
        return $this;
    }
    /**
     * @return int|null
     */
    public function getQuantity(): ?int
    {
        return $this->quantity;
    }
    /**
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
     * EXCEEDED: the window's quota
     *
     * @return int|null
     */
    public function getQuota(): ?int
    {
        return $this->quota;
    }
    /**
     * EXCEEDED: the window's quota
     *
     * @param int|null $quota
     *
     * @return self
     */
    public function setQuota(?int $quota): self
    {
        $this->initialized['quota'] = true;
        $this->quota = $quota;
        return $this;
    }
    /**
     * ALLOWED: quota - used - quantity in the tightest window
     *
     * @return int|null
     */
    public function getRemaining(): ?int
    {
        return $this->remaining;
    }
    /**
     * ALLOWED: quota - used - quantity in the tightest window
     *
     * @param int|null $remaining
     *
     * @return self
     */
    public function setRemaining(?int $remaining): self
    {
        $this->initialized['remaining'] = true;
        $this->remaining = $remaining;
        return $this;
    }
    /**
     * EXCEEDED: what the client used in the window
     *
     * @return int|null
     */
    public function getUsed(): ?int
    {
        return $this->used;
    }
    /**
     * EXCEEDED: what the client used in the window
     *
     * @param int|null $used
     *
     * @return self
     */
    public function setUsed(?int $used): self
    {
        $this->initialized['used'] = true;
        $this->used = $used;
        return $this;
    }
    /**
     * The UTC window the answer is about
     *
     * @return string|null
     */
    public function getWindow(): ?string
    {
        return $this->window;
    }
    /**
     * The UTC window the answer is about
     *
     * @param string|null $window
     *
     * @return self
     */
    public function setWindow(?string $window): self
    {
        $this->initialized['window'] = true;
        $this->window = $window;
        return $this;
    }
    /**
     * When the window ends: an EXCEEDED caller can retry then
     *
     * @return \DateTime|null
     */
    public function getWindowEndsAt(): ?\DateTime
    {
        return $this->windowEndsAt;
    }
    /**
     * When the window ends: an EXCEEDED caller can retry then
     *
     * @param \DateTime|null $windowEndsAt
     *
     * @return self
     */
    public function setWindowEndsAt(?\DateTime $windowEndsAt): self
    {
        $this->initialized['windowEndsAt'] = true;
        $this->windowEndsAt = $windowEndsAt;
        return $this;
    }
}