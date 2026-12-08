<?php

namespace FlowCatalyst\Generated\Model;

class MailDomainResponse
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
     * @var \DateTime|null
     */
    protected $checkedAt;
    /**
     * Absent: a domain of the platform's own
     *
     * @var string|null
     */
    protected $clientId;
    /**
     * @var string|null
     */
    protected $domain;
    /**
     * @var string|null
     */
    protected $id;
    /**
     * @var bool|null
     */
    protected $ownershipFound;
    /**
     * Each provider's status for the domain
     *
     * @var array<string, string>|null
     */
    protected $providers;
    /**
     * The DNS records to publish
     *
     * @var list<DNSRecord>|null
     */
    protected $records;
    /**
     * @var string|null
     */
    protected $status;
    /**
     * @var \DateTime|null
     */
    protected $verifiedAt;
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
     * @return \DateTime|null
     */
    public function getCheckedAt(): ?\DateTime
    {
        return $this->checkedAt;
    }
    /**
     * @param \DateTime|null $checkedAt
     *
     * @return self
     */
    public function setCheckedAt(?\DateTime $checkedAt): self
    {
        $this->initialized['checkedAt'] = true;
        $this->checkedAt = $checkedAt;
        return $this;
    }
    /**
     * Absent: a domain of the platform's own
     *
     * @return string|null
     */
    public function getClientId(): ?string
    {
        return $this->clientId;
    }
    /**
     * Absent: a domain of the platform's own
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
     * @return string|null
     */
    public function getDomain(): ?string
    {
        return $this->domain;
    }
    /**
     * @param string|null $domain
     *
     * @return self
     */
    public function setDomain(?string $domain): self
    {
        $this->initialized['domain'] = true;
        $this->domain = $domain;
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
     * @return bool|null
     */
    public function getOwnershipFound(): ?bool
    {
        return $this->ownershipFound;
    }
    /**
     * @param bool|null $ownershipFound
     *
     * @return self
     */
    public function setOwnershipFound(?bool $ownershipFound): self
    {
        $this->initialized['ownershipFound'] = true;
        $this->ownershipFound = $ownershipFound;
        return $this;
    }
    /**
     * Each provider's status for the domain
     *
     * @return array<string, string>|null
     */
    public function getProviders(): ?iterable
    {
        return $this->providers;
    }
    /**
     * Each provider's status for the domain
     *
     * @param array<string, string>|null $providers
     *
     * @return self
     */
    public function setProviders(?iterable $providers): self
    {
        $this->initialized['providers'] = true;
        $this->providers = $providers;
        return $this;
    }
    /**
     * The DNS records to publish
     *
     * @return list<DNSRecord>|null
     */
    public function getRecords(): ?array
    {
        return $this->records;
    }
    /**
     * The DNS records to publish
     *
     * @param list<DNSRecord>|null $records
     *
     * @return self
     */
    public function setRecords(?array $records): self
    {
        $this->initialized['records'] = true;
        $this->records = $records;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getStatus(): ?string
    {
        return $this->status;
    }
    /**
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
    /**
     * @return \DateTime|null
     */
    public function getVerifiedAt(): ?\DateTime
    {
        return $this->verifiedAt;
    }
    /**
     * @param \DateTime|null $verifiedAt
     *
     * @return self
     */
    public function setVerifiedAt(?\DateTime $verifiedAt): self
    {
        $this->initialized['verifiedAt'] = true;
        $this->verifiedAt = $verifiedAt;
        return $this;
    }
}