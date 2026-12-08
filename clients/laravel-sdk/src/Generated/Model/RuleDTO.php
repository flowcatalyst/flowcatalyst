<?php

namespace FlowCatalyst\Generated\Model;

class RuleDTO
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
     * @var list<ClauseDTO>|null
     */
    protected $clauses;
    /**
     * @var string|null
     */
    protected $id;
    /**
     * @var RolloutDTO|null
     */
    protected $rollout;
    /**
     * @var mixed|null
     */
    protected $value;
    /**
     * @return list<ClauseDTO>|null
     */
    public function getClauses(): ?array
    {
        return $this->clauses;
    }
    /**
     * @param list<ClauseDTO>|null $clauses
     *
     * @return self
     */
    public function setClauses(?array $clauses): self
    {
        $this->initialized['clauses'] = true;
        $this->clauses = $clauses;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getId(): ?string
    {
        return $this->id;
    }
    /**
     * @param string|null $id
     *
     * @return self
     */
    public function setId(?string $id): self
    {
        $this->initialized['id'] = true;
        $this->id = $id;
        return $this;
    }
    /**
     * @return RolloutDTO|null
     */
    public function getRollout(): ?RolloutDTO
    {
        return $this->rollout;
    }
    /**
     * @param RolloutDTO|null $rollout
     *
     * @return self
     */
    public function setRollout(?RolloutDTO $rollout): self
    {
        $this->initialized['rollout'] = true;
        $this->rollout = $rollout;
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