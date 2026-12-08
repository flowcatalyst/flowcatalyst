<?php

namespace FlowCatalyst\Generated\Model;

class SnapshotFlagState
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
     * @var array<string, SnapshotClientOverride>|null
     */
    protected $clientOverrides;
    /**
     * @var mixed|null
     */
    protected $defaultValue;
    /**
     * @var string|null
     */
    protected $key;
    /**
     * @var bool|null
     */
    protected $killed;
    /**
     * @var list<Rule>|null
     */
    protected $rules;
    /**
     * @var string|null
     */
    protected $salt;
    /**
     * @var string|null
     */
    protected $valueType;
    /**
     * @return array<string, SnapshotClientOverride>|null
     */
    public function getClientOverrides(): ?iterable
    {
        return $this->clientOverrides;
    }
    /**
     * @param array<string, SnapshotClientOverride>|null $clientOverrides
     *
     * @return self
     */
    public function setClientOverrides(?iterable $clientOverrides): self
    {
        $this->initialized['clientOverrides'] = true;
        $this->clientOverrides = $clientOverrides;
        return $this;
    }
    /**
     * @return mixed
     */
    public function getDefaultValue()
    {
        return $this->defaultValue;
    }
    /**
     * @param mixed $defaultValue
     *
     * @return self
     */
    public function setDefaultValue($defaultValue): self
    {
        $this->initialized['defaultValue'] = true;
        $this->defaultValue = $defaultValue;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getKey(): ?string
    {
        return $this->key;
    }
    /**
     * @param string|null $key
     *
     * @return self
     */
    public function setKey(?string $key): self
    {
        $this->initialized['key'] = true;
        $this->key = $key;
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
     * @return list<Rule>|null
     */
    public function getRules(): ?array
    {
        return $this->rules;
    }
    /**
     * @param list<Rule>|null $rules
     *
     * @return self
     */
    public function setRules(?array $rules): self
    {
        $this->initialized['rules'] = true;
        $this->rules = $rules;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getSalt(): ?string
    {
        return $this->salt;
    }
    /**
     * @param string|null $salt
     *
     * @return self
     */
    public function setSalt(?string $salt): self
    {
        $this->initialized['salt'] = true;
        $this->salt = $salt;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getValueType(): ?string
    {
        return $this->valueType;
    }
    /**
     * @param string|null $valueType
     *
     * @return self
     */
    public function setValueType(?string $valueType): self
    {
        $this->initialized['valueType'] = true;
        $this->valueType = $valueType;
        return $this;
    }
}