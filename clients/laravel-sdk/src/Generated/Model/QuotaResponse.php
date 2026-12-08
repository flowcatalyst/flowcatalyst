<?php

namespace FlowCatalyst\Generated\Model;

class QuotaResponse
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
     * @var string|null
     */
    protected $clientId;
    /**
     * @var string|null
     */
    protected $clientIdentifier;
    /**
     * @var string|null
     */
    protected $clientName;
    /**
     * @var string|null
     */
    protected $id;
    /**
     * @var string|null
     */
    protected $meter;
    /**
     * @var string|null
     */
    protected $meterName;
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
     * @var string|null
     */
    protected $unit;
    /**
     * @var \DateTime|null
     */
    protected $updatedAt;
    /**
     * @var string|null
     */
    protected $updatedBy;
    /**
     * @return string|null
     */
    public function getClientId(): ?string
    {
        return $this->clientId;
    }
    /**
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
    public function getClientIdentifier(): ?string
    {
        return $this->clientIdentifier;
    }
    /**
     * @param string|null $clientIdentifier
     *
     * @return self
     */
    public function setClientIdentifier(?string $clientIdentifier): self
    {
        $this->initialized['clientIdentifier'] = true;
        $this->clientIdentifier = $clientIdentifier;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getClientName(): ?string
    {
        return $this->clientName;
    }
    /**
     * @param string|null $clientName
     *
     * @return self
     */
    public function setClientName(?string $clientName): self
    {
        $this->initialized['clientName'] = true;
        $this->clientName = $clientName;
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
    public function getUpdatedBy(): ?string
    {
        return $this->updatedBy;
    }
    /**
     * @param string|null $updatedBy
     *
     * @return self
     */
    public function setUpdatedBy(?string $updatedBy): self
    {
        $this->initialized['updatedBy'] = true;
        $this->updatedBy = $updatedBy;
        return $this;
    }
}