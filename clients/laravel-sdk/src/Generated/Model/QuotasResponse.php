<?php

namespace FlowCatalyst\Generated\Model;

class QuotasResponse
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
     * @var list<QuotaResponse>|null
     */
    protected $quotas;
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
     * @return list<QuotaResponse>|null
     */
    public function getQuotas(): ?array
    {
        return $this->quotas;
    }
    /**
     * @param list<QuotaResponse>|null $quotas
     *
     * @return self
     */
    public function setQuotas(?array $quotas): self
    {
        $this->initialized['quotas'] = true;
        $this->quotas = $quotas;
        return $this;
    }
}