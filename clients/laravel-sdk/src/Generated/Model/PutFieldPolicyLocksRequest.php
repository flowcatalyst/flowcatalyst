<?php

namespace FlowCatalyst\Generated\Model;

use FlowCatalyst\Generated\Runtime\AdditionalAndPatternProperties;
use FlowCatalyst\Generated\Runtime\AdditionalPropertiesInterface;
class PutFieldPolicyLocksRequest implements AdditionalPropertiesInterface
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
     * The members applications may not override; an existing override of one is kept and does not apply
     *
     * @var list<string>|null
     */
    protected $lockedMembers;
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
     * The members applications may not override; an existing override of one is kept and does not apply
     *
     * @return list<string>|null
     */
    public function getLockedMembers(): ?array
    {
        return $this->lockedMembers;
    }
    /**
     * The members applications may not override; an existing override of one is kept and does not apply
     *
     * @param list<string>|null $lockedMembers
     *
     * @return self
     */
    public function setLockedMembers(?array $lockedMembers): self
    {
        $this->initialized['lockedMembers'] = true;
        $this->lockedMembers = $lockedMembers;
        return $this;
    }
    public function definedProperties(): array
    {
        return ['dollarSchema' => ['$schema', 'getDollarSchema', 'setDollarSchema'], 'lockedMembers' => ['lockedMembers', 'getLockedMembers', 'setLockedMembers']];
    }
}