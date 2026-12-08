<?php

namespace FlowCatalyst\Generated\Model;

class StatementsResponse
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
     * @var list<StatementSummary>|null
     */
    protected $statements;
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
     * @return list<StatementSummary>|null
     */
    public function getStatements(): ?array
    {
        return $this->statements;
    }
    /**
     * @param list<StatementSummary>|null $statements
     *
     * @return self
     */
    public function setStatements(?array $statements): self
    {
        $this->initialized['statements'] = true;
        $this->statements = $statements;
        return $this;
    }
}