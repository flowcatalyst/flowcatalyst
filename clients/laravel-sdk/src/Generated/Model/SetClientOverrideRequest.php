<?php

namespace FlowCatalyst\Generated\Model;

use FlowCatalyst\Generated\Runtime\AdditionalAndPatternProperties;
use FlowCatalyst\Generated\Runtime\AdditionalPropertiesInterface;
class SetClientOverrideRequest implements AdditionalPropertiesInterface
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
     * @var bool|null
     */
    protected $clearValue;
    /**
     * @var bool|null
     */
    protected $locked;
    /**
     * @var list<RuleDTO>|null
     */
    protected $subRules;
    /**
     * @var mixed|null
     */
    protected $value;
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
     * @return bool|null
     */
    public function getClearValue(): ?bool
    {
        return $this->clearValue;
    }
    /**
     * @param bool|null $clearValue
     *
     * @return self
     */
    public function setClearValue(?bool $clearValue): self
    {
        $this->initialized['clearValue'] = true;
        $this->clearValue = $clearValue;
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
     * @return list<RuleDTO>|null
     */
    public function getSubRules(): ?array
    {
        return $this->subRules;
    }
    /**
     * @param list<RuleDTO>|null $subRules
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
    public function definedProperties(): array
    {
        return ['dollarSchema' => ['$schema', 'getDollarSchema', 'setDollarSchema'], 'clearValue' => ['clearValue', 'getClearValue', 'setClearValue'], 'locked' => ['locked', 'getLocked', 'setLocked'], 'subRules' => ['subRules', 'getSubRules', 'setSubRules'], 'value' => ['value', 'getValue', 'setValue']];
    }
}