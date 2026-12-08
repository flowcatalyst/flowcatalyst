<?php

namespace FlowCatalyst\Generated\Model;

class OffboardingResponse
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
    protected $announcedAt;
    /**
     * The operator who announced it
     *
     * @var string|null
     */
    protected $announcedBy;
    /**
     * The application's code; absent when the application no longer exists
     *
     * @var string|null
     */
    protected $applicationCode;
    /**
     * @var string|null
     */
    protected $applicationId;
    /**
     * @var \DateTime|null
     */
    protected $cancelledAt;
    /**
     * @var string|null
     */
    protected $cancelledBy;
    /**
     * @var \DateTime|null
     */
    protected $claimedAt;
    /**
     * @var string|null
     */
    protected $clientId;
    /**
     * When the platform removed the entitlement and the application's values for the client
     *
     * @var \DateTime|null
     */
    protected $entitlementRemovedAt;
    /**
     * The offboarding's id (cof_...)
     *
     * @var string|null
     */
    protected $id;
    /**
     * @var \DateTime|null
     */
    protected $keyDestroyedAt;
    /**
     * @var \DateTime|null
     */
    protected $noCopyAfter;
    /**
     * By when the application must have destroyed the client's data and key
     *
     * @var \DateTime|null
     */
    protected $offboardDate;
    /**
     * @var \DateTime|null
     */
    protected $purgeStartedAt;
    /**
     * @var \DateTime|null
     */
    protected $purgedAt;
    /**
     * @var \DateTime|null
     */
    protected $reportedAt;
    /**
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
     * @return \DateTime|null
     */
    public function getAnnouncedAt(): ?\DateTime
    {
        return $this->announcedAt;
    }
    /**
     * @param \DateTime|null $announcedAt
     *
     * @return self
     */
    public function setAnnouncedAt(?\DateTime $announcedAt): self
    {
        $this->initialized['announcedAt'] = true;
        $this->announcedAt = $announcedAt;
        return $this;
    }
    /**
     * The operator who announced it
     *
     * @return string|null
     */
    public function getAnnouncedBy(): ?string
    {
        return $this->announcedBy;
    }
    /**
     * The operator who announced it
     *
     * @param string|null $announcedBy
     *
     * @return self
     */
    public function setAnnouncedBy(?string $announcedBy): self
    {
        $this->initialized['announcedBy'] = true;
        $this->announcedBy = $announcedBy;
        return $this;
    }
    /**
     * The application's code; absent when the application no longer exists
     *
     * @return string|null
     */
    public function getApplicationCode(): ?string
    {
        return $this->applicationCode;
    }
    /**
     * The application's code; absent when the application no longer exists
     *
     * @param string|null $applicationCode
     *
     * @return self
     */
    public function setApplicationCode(?string $applicationCode): self
    {
        $this->initialized['applicationCode'] = true;
        $this->applicationCode = $applicationCode;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getApplicationId(): ?string
    {
        return $this->applicationId;
    }
    /**
     * @param string|null $applicationId
     *
     * @return self
     */
    public function setApplicationId(?string $applicationId): self
    {
        $this->initialized['applicationId'] = true;
        $this->applicationId = $applicationId;
        return $this;
    }
    /**
     * @return \DateTime|null
     */
    public function getCancelledAt(): ?\DateTime
    {
        return $this->cancelledAt;
    }
    /**
     * @param \DateTime|null $cancelledAt
     *
     * @return self
     */
    public function setCancelledAt(?\DateTime $cancelledAt): self
    {
        $this->initialized['cancelledAt'] = true;
        $this->cancelledAt = $cancelledAt;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getCancelledBy(): ?string
    {
        return $this->cancelledBy;
    }
    /**
     * @param string|null $cancelledBy
     *
     * @return self
     */
    public function setCancelledBy(?string $cancelledBy): self
    {
        $this->initialized['cancelledBy'] = true;
        $this->cancelledBy = $cancelledBy;
        return $this;
    }
    /**
     * @return \DateTime|null
     */
    public function getClaimedAt(): ?\DateTime
    {
        return $this->claimedAt;
    }
    /**
     * @param \DateTime|null $claimedAt
     *
     * @return self
     */
    public function setClaimedAt(?\DateTime $claimedAt): self
    {
        $this->initialized['claimedAt'] = true;
        $this->claimedAt = $claimedAt;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getClientId(): ?string
    {
        return $this->clientId;
    }
    /**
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
     * When the platform removed the entitlement and the application's values for the client
     *
     * @return \DateTime|null
     */
    public function getEntitlementRemovedAt(): ?\DateTime
    {
        return $this->entitlementRemovedAt;
    }
    /**
     * When the platform removed the entitlement and the application's values for the client
     *
     * @param \DateTime|null $entitlementRemovedAt
     *
     * @return self
     */
    public function setEntitlementRemovedAt(?\DateTime $entitlementRemovedAt): self
    {
        $this->initialized['entitlementRemovedAt'] = true;
        $this->entitlementRemovedAt = $entitlementRemovedAt;
        return $this;
    }
    /**
     * The offboarding's id (cof_...)
     *
     * @return string|null
     */
    public function getId(): ?string
    {
        return $this->id;
    }
    /**
     * The offboarding's id (cof_...)
     *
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
     * @return \DateTime|null
     */
    public function getKeyDestroyedAt(): ?\DateTime
    {
        return $this->keyDestroyedAt;
    }
    /**
     * @param \DateTime|null $keyDestroyedAt
     *
     * @return self
     */
    public function setKeyDestroyedAt(?\DateTime $keyDestroyedAt): self
    {
        $this->initialized['keyDestroyedAt'] = true;
        $this->keyDestroyedAt = $keyDestroyedAt;
        return $this;
    }
    /**
     * @return \DateTime|null
     */
    public function getNoCopyAfter(): ?\DateTime
    {
        return $this->noCopyAfter;
    }
    /**
     * @param \DateTime|null $noCopyAfter
     *
     * @return self
     */
    public function setNoCopyAfter(?\DateTime $noCopyAfter): self
    {
        $this->initialized['noCopyAfter'] = true;
        $this->noCopyAfter = $noCopyAfter;
        return $this;
    }
    /**
     * By when the application must have destroyed the client's data and key
     *
     * @return \DateTime|null
     */
    public function getOffboardDate(): ?\DateTime
    {
        return $this->offboardDate;
    }
    /**
     * By when the application must have destroyed the client's data and key
     *
     * @param \DateTime|null $offboardDate
     *
     * @return self
     */
    public function setOffboardDate(?\DateTime $offboardDate): self
    {
        $this->initialized['offboardDate'] = true;
        $this->offboardDate = $offboardDate;
        return $this;
    }
    /**
     * @return \DateTime|null
     */
    public function getPurgeStartedAt(): ?\DateTime
    {
        return $this->purgeStartedAt;
    }
    /**
     * @param \DateTime|null $purgeStartedAt
     *
     * @return self
     */
    public function setPurgeStartedAt(?\DateTime $purgeStartedAt): self
    {
        $this->initialized['purgeStartedAt'] = true;
        $this->purgeStartedAt = $purgeStartedAt;
        return $this;
    }
    /**
     * @return \DateTime|null
     */
    public function getPurgedAt(): ?\DateTime
    {
        return $this->purgedAt;
    }
    /**
     * @param \DateTime|null $purgedAt
     *
     * @return self
     */
    public function setPurgedAt(?\DateTime $purgedAt): self
    {
        $this->initialized['purgedAt'] = true;
        $this->purgedAt = $purgedAt;
        return $this;
    }
    /**
     * @return \DateTime|null
     */
    public function getReportedAt(): ?\DateTime
    {
        return $this->reportedAt;
    }
    /**
     * @param \DateTime|null $reportedAt
     *
     * @return self
     */
    public function setReportedAt(?\DateTime $reportedAt): self
    {
        $this->initialized['reportedAt'] = true;
        $this->reportedAt = $reportedAt;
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
}