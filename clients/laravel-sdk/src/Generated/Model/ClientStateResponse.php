<?php

namespace FlowCatalyst\Generated\Model;

class ClientStateResponse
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
     * The client's id (clt_...)
     *
     * @var string|null
     */
    protected $clientId;
    /**
     * The application is enabled for the client
     *
     * @var bool|null
     */
    protected $enabled;
    /**
     * When the entitlement row was created
     *
     * @var \DateTime|null
     */
    protected $entitledAt;
    /**
     * The client's identifier; it cannot be changed
     *
     * @var string|null
     */
    protected $identifier;
    /**
     * @var ClientStateOffboarding|null
     */
    protected $offboarding;
    /**
     * Rises with every change to any member of this answer; 0 when it has not changed since revisions began
     *
     * @var int|null
     */
    protected $revision;
    /**
     * The client's status
     *
     * @var string|null
     */
    protected $status;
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
     * The client's id (clt_...)
     *
     * @return string|null
     */
    public function getClientId(): ?string
    {
        return $this->clientId;
    }
    /**
     * The client's id (clt_...)
     *
     * @param string|null $clientId
     *
     * @return self
     */
    public function setClientId(?string $clientId): self
    {
        $this->initialized['clientId'] = true;
        $this->clientId = $clientId;
        return $this;
    }
    /**
     * The application is enabled for the client
     *
     * @return bool|null
     */
    public function getEnabled(): ?bool
    {
        return $this->enabled;
    }
    /**
     * The application is enabled for the client
     *
     * @param bool|null $enabled
     *
     * @return self
     */
    public function setEnabled(?bool $enabled): self
    {
        $this->initialized['enabled'] = true;
        $this->enabled = $enabled;
        return $this;
    }
    /**
     * When the entitlement row was created
     *
     * @return \DateTime|null
     */
    public function getEntitledAt(): ?\DateTime
    {
        return $this->entitledAt;
    }
    /**
     * When the entitlement row was created
     *
     * @param \DateTime|null $entitledAt
     *
     * @return self
     */
    public function setEntitledAt(?\DateTime $entitledAt): self
    {
        $this->initialized['entitledAt'] = true;
        $this->entitledAt = $entitledAt;
        return $this;
    }
    /**
     * The client's identifier; it cannot be changed
     *
     * @return string|null
     */
    public function getIdentifier(): ?string
    {
        return $this->identifier;
    }
    /**
     * The client's identifier; it cannot be changed
     *
     * @param string|null $identifier
     *
     * @return self
     */
    public function setIdentifier(?string $identifier): self
    {
        $this->initialized['identifier'] = true;
        $this->identifier = $identifier;
        return $this;
    }
    /**
     * @return ClientStateOffboarding|null
     */
    public function getOffboarding(): ?ClientStateOffboarding
    {
        return $this->offboarding;
    }
    /**
     * @param ClientStateOffboarding|null $offboarding
     *
     * @return self
     */
    public function setOffboarding(?ClientStateOffboarding $offboarding): self
    {
        $this->initialized['offboarding'] = true;
        $this->offboarding = $offboarding;
        return $this;
    }
    /**
     * Rises with every change to any member of this answer; 0 when it has not changed since revisions began
     *
     * @return int|null
     */
    public function getRevision(): ?int
    {
        return $this->revision;
    }
    /**
     * Rises with every change to any member of this answer; 0 when it has not changed since revisions began
     *
     * @param int|null $revision
     *
     * @return self
     */
    public function setRevision(?int $revision): self
    {
        $this->initialized['revision'] = true;
        $this->revision = $revision;
        return $this;
    }
    /**
     * The client's status
     *
     * @return string|null
     */
    public function getStatus(): ?string
    {
        return $this->status;
    }
    /**
     * The client's status
     *
     * @param string|null $status
     *
     * @return self
     */
    public function setStatus(?string $status): self
    {
        $this->initialized['status'] = true;
        $this->status = $status;
        return $this;
    }
}