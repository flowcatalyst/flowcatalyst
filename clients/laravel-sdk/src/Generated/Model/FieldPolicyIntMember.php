<?php

namespace FlowCatalyst\Generated\Model;

class FieldPolicyIntMember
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
     * @var int|null
     */
    protected $effective;
    /**
     * @var bool|null
     */
    protected $locked;
    /**
     * The application's own value; null when it follows the client
     *
     * @var int|null
     */
    protected $override;
    /**
     * @var bool|null
     */
    protected $overruled;
    /**
     * @var string|null
     */
    protected $source;
    /**
     * @return int|null
     */
    public function getEffective(): ?int
    {
        return $this->effective;
    }
    /**
     * @param int|null $effective
     *
     * @return self
     */
    public function setEffective(?int $effective): self
    {
        $this->initialized['effective'] = true;
        $this->effective = $effective;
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
     * The application's own value; null when it follows the client
     *
     * @return int|null
     */
    public function getOverride(): ?int
    {
        return $this->override;
    }
    /**
     * The application's own value; null when it follows the client
     *
     * @param int|null $override
     *
     * @return self
     */
    public function setOverride(?int $override): self
    {
        $this->initialized['override'] = true;
        $this->override = $override;
        return $this;
    }
    /**
     * @return bool|null
     */
    public function getOverruled(): ?bool
    {
        return $this->overruled;
    }
    /**
     * @param bool|null $overruled
     *
     * @return self
     */
    public function setOverruled(?bool $overruled): self
    {
        $this->initialized['overruled'] = true;
        $this->overruled = $overruled;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getSource(): ?string
    {
        return $this->source;
    }
    /**
     * @param string|null $source
     *
     * @return self
     */
    public function setSource(?string $source): self
    {
        $this->initialized['source'] = true;
        $this->source = $source;
        return $this;
    }
}