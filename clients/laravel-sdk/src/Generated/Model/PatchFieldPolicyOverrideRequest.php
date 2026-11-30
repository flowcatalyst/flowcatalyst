<?php

namespace FlowCatalyst\Generated\Model;

use FlowCatalyst\Generated\Runtime\AdditionalAndPatternProperties;
use FlowCatalyst\Generated\Runtime\AdditionalPropertiesInterface;
class PatchFieldPolicyOverrideRequest implements AdditionalPropertiesInterface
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
     * Members that follow the client again
     *
     * @var list<string>|null
     */
    protected $clear;
    /**
     * @var FieldPolicyOverrideValues|null
     */
    protected $set;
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
     * Members that follow the client again
     *
     * @return list<string>|null
     */
    public function getClear(): ?array
    {
        return $this->clear;
    }
    /**
     * Members that follow the client again
     *
     * @param list<string>|null $clear
     *
     * @return self
     */
    public function setClear(?array $clear): self
    {
        $this->initialized['clear'] = true;
        $this->clear = $clear;
        return $this;
    }
    /**
     * @return FieldPolicyOverrideValues|null
     */
    public function getSet(): ?FieldPolicyOverrideValues
    {
        return $this->set;
    }
    /**
     * @param FieldPolicyOverrideValues|null $set
     *
     * @return self
     */
    public function setSet(?FieldPolicyOverrideValues $set): self
    {
        $this->initialized['set'] = true;
        $this->set = $set;
        return $this;
    }
    public function definedProperties(): array
    {
        return ['dollarSchema' => ['$schema', 'getDollarSchema', 'setDollarSchema'], 'clear' => ['clear', 'getClear', 'setClear'], 'set' => ['set', 'getSet', 'setSet']];
    }
}