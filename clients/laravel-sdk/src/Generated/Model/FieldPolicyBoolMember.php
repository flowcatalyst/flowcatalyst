<?php

namespace FlowCatalyst\Generated\Model;

class FieldPolicyBoolMember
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
     * @var bool|null
     */
    protected $effective;
    /**
     * The client does not let its applications override this member (set by platform administrators)
     *
     * @var bool|null
     */
    protected $locked;
    /**
     * The application's own value; null when it follows the client
     *
     * @var bool|null
     */
    protected $override;
    /**
     * The application has an override that does not apply: the client locked the member, or the application is not active and enabled for the client
     *
     * @var bool|null
     */
    protected $overruled;
    /**
     * DEFAULT: the client has no policy of its own; CLIENT: the client's policy; APPLICATION: this application's override
     *
     * @var string|null
     */
    protected $source;
    /**
     * @return bool|null
     */
    public function getEffective(): ?bool
    {
        return $this->effective;
    }
    /**
     * @param bool|null $effective
     *
     * @return self
     */
    public function setEffective(?bool $effective): self
    {
        $this->initialized['effective'] = true;
        $this->effective = $effective;
        return $this;
    }
    /**
     * The client does not let its applications override this member (set by platform administrators)
     *
     * @return bool|null
     */
    public function getLocked(): ?bool
    {
        return $this->locked;
    }
    /**
     * The client does not let its applications override this member (set by platform administrators)
     *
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
     * @return bool|null
     */
    public function getOverride(): ?bool
    {
        return $this->override;
    }
    /**
     * The application's own value; null when it follows the client
     *
     * @param bool|null $override
     *
     * @return self
     */
    public function setOverride(?bool $override): self
    {
        $this->initialized['override'] = true;
        $this->override = $override;
        return $this;
    }
    /**
     * The application has an override that does not apply: the client locked the member, or the application is not active and enabled for the client
     *
     * @return bool|null
     */
    public function getOverruled(): ?bool
    {
        return $this->overruled;
    }
    /**
     * The application has an override that does not apply: the client locked the member, or the application is not active and enabled for the client
     *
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
     * DEFAULT: the client has no policy of its own; CLIENT: the client's policy; APPLICATION: this application's override
     *
     * @return string|null
     */
    public function getSource(): ?string
    {
        return $this->source;
    }
    /**
     * DEFAULT: the client has no policy of its own; CLIENT: the client's policy; APPLICATION: this application's override
     *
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