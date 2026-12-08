<?php

namespace FlowCatalyst\Generated\Model;

class SnapshotClientOverride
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
    protected $clientIdentifier;
    /**
     * @var bool|null
     */
    protected $locked;
    /**
     * @var list<Rule>|null
     */
    protected $subRules;
    /**
     * @var mixed|null
     */
    protected $value;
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
     * @return bool|null
     */
    public function getLocked(): ?bool
    {
        return $this->locked;
    }
    /**
     * @param bool|null $locked
     *
     * @return self
     */
    public function setLocked(?bool $locked): self
    {
        $this->initialized['locked'] = true;
        $this->locked = $locked;
        return $this;
    }
    /**
     * @return list<Rule>|null
     */
    public function getSubRules(): ?array
    {
        return $this->subRules;
    }
    /**
     * @param list<Rule>|null $subRules
     *
     * @return self
     */
    public function setSubRules(?array $subRules): self
    {
        $this->initialized['subRules'] = true;
        $this->subRules = $subRules;
        return $this;
    }
    /**
     * @return mixed
     */
    public function getValue()
    {
        return $this->value;
    }
    /**
     * @param mixed $value
     *
     * @return self
     */
    public function setValue($value): self
    {
        $this->initialized['value'] = true;
        $this->value = $value;
        return $this;
    }
}