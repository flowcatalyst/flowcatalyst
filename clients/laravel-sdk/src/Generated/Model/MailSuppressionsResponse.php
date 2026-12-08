<?php

namespace FlowCatalyst\Generated\Model;

class MailSuppressionsResponse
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
     * @var list<MailSuppressionResponse>|null
     */
    protected $suppressions;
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
     * @return list<MailSuppressionResponse>|null
     */
    public function getSuppressions(): ?array
    {
        return $this->suppressions;
    }
    /**
     * @param list<MailSuppressionResponse>|null $suppressions
     *
     * @return self
     */
    public function setSuppressions(?array $suppressions): self
    {
        $this->initialized['suppressions'] = true;
        $this->suppressions = $suppressions;
        return $this;
    }
}