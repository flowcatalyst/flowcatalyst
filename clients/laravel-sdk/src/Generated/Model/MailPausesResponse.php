<?php

namespace FlowCatalyst\Generated\Model;

class MailPausesResponse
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
     * @var list<MailPauseResponse>|null
     */
    protected $pauses;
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
     * @return list<MailPauseResponse>|null
     */
    public function getPauses(): ?array
    {
        return $this->pauses;
    }
    /**
     * @param list<MailPauseResponse>|null $pauses
     *
     * @return self
     */
    public function setPauses(?array $pauses): self
    {
        $this->initialized['pauses'] = true;
        $this->pauses = $pauses;
        return $this;
    }
}