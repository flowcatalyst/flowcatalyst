<?php

namespace FlowCatalyst\Generated\Model;

use FlowCatalyst\Generated\Runtime\AdditionalAndPatternProperties;
use FlowCatalyst\Generated\Runtime\AdditionalPropertiesInterface;
class SetQuotaRequest implements AdditionalPropertiesInterface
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
     * The meter's code
     *
     * @var string|null
     */
    protected $meter;
    /**
     * The limit per UTC day; omitted is none
     *
     * @var int|null
     */
    protected $perDay;
    /**
     * The limit per UTC hour; omitted is none
     *
     * @var int|null
     */
    protected $perHour;
    /**
     * The limit per UTC calendar month; omitted is none
     *
     * @var int|null
     */
    protected $perMonth;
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
     * The limit per UTC day; omitted is none
     *
     * @return int|null
     */
    public function getPerDay(): ?int
    {
        return $this->perDay;
    }
    /**
     * The limit per UTC day; omitted is none
     *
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
     * The limit per UTC hour; omitted is none
     *
     * @return int|null
     */
    public function getPerHour(): ?int
    {
        return $this->perHour;
    }
    /**
     * The limit per UTC hour; omitted is none
     *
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
     * The limit per UTC calendar month; omitted is none
     *
     * @return int|null
     */
    public function getPerMonth(): ?int
    {
        return $this->perMonth;
    }
    /**
     * The limit per UTC calendar month; omitted is none
     *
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
    public function definedProperties(): array
    {
        return ['dollarSchema' => ['$schema', 'getDollarSchema', 'setDollarSchema'], 'clientId' => ['clientId', 'getClientId', 'setClientId'], 'meter' => ['meter', 'getMeter', 'setMeter'], 'perDay' => ['perDay', 'getPerDay', 'setPerDay'], 'perHour' => ['perHour', 'getPerHour', 'setPerHour'], 'perMonth' => ['perMonth', 'getPerMonth', 'setPerMonth']];
    }
}