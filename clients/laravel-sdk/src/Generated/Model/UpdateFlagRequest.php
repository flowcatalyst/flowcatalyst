<?php

namespace FlowCatalyst\Generated\Model;

use FlowCatalyst\Generated\Runtime\AdditionalAndPatternProperties;
use FlowCatalyst\Generated\Runtime\AdditionalPropertiesInterface;
class UpdateFlagRequest implements AdditionalPropertiesInterface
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
    protected $clearDefaultOverride;
    /**
     * @var mixed|null
     */
    protected $defaultOverride;
    /**
     * @var bool|null
     */
    protected $killed;
    /**
     * @var bool|null
     */
    protected $rotateSalt;
    /**
     * @var list<RuleDTO>|null
     */
    protected $rules;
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
    public function getClearDefaultOverride(): ?bool
    {
        return $this->clearDefaultOverride;
    }
    /**
     * @param bool|null $clearDefaultOverride
     *
     * @return self
     */
    public function setClearDefaultOverride(?bool $clearDefaultOverride): self
    {
        $this->initialized['clearDefaultOverride'] = true;
        $this->clearDefaultOverride = $clearDefaultOverride;
        return $this;
    }
    /**
     * @return mixed
     */
    public function getDefaultOverride()
    {
        return $this->defaultOverride;
    }
    /**
     * @param mixed $defaultOverride
     *
     * @return self
     */
    public function setDefaultOverride($defaultOverride): self
    {
        $this->initialized['defaultOverride'] = true;
        $this->defaultOverride = $defaultOverride;
        return $this;
    }
    /**
     * @return bool|null
     */
    public function getKilled(): ?bool
    {
        return $this->killed;
    }
    /**
     * @param bool|null $killed
     *
     * @return self
     */
    public function setKilled(?bool $killed): self
    {
        $this->initialized['killed'] = true;
        $this->killed = $killed;
        return $this;
    }
    /**
     * @return bool|null
     */
    public function getRotateSalt(): ?bool
    {
        return $this->rotateSalt;
    }
    /**
     * @param bool|null $rotateSalt
     *
     * @return self
     */
    public function setRotateSalt(?bool $rotateSalt): self
    {
        $this->initialized['rotateSalt'] = true;
        $this->rotateSalt = $rotateSalt;
        return $this;
    }
    /**
     * @return list<RuleDTO>|null
     */
    public function getRules(): ?array
    {
        return $this->rules;
    }
    /**
     * @param list<RuleDTO>|null $rules
     *
     * @return self
     */
    public function setRules(?array $rules): self
    {
        $this->initialized['rules'] = true;
        $this->rules = $rules;
        return $this;
    }
    public function definedProperties(): array
    {
        return ['dollarSchema' => ['$schema', 'getDollarSchema', 'setDollarSchema'], 'clearDefaultOverride' => ['clearDefaultOverride', 'getClearDefaultOverride', 'setClearDefaultOverride'], 'defaultOverride' => ['defaultOverride', 'getDefaultOverride', 'setDefaultOverride'], 'killed' => ['killed', 'getKilled', 'setKilled'], 'rotateSalt' => ['rotateSalt', 'getRotateSalt', 'setRotateSalt'], 'rules' => ['rules', 'getRules', 'setRules']];
    }
}