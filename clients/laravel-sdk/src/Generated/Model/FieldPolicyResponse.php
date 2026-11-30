<?php

namespace FlowCatalyst\Generated\Model;

class FieldPolicyResponse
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
     * @var bool|null
     */
    protected $badgeOnlyLogin;
    /**
     * @var string|null
     */
    protected $clientId;
    /**
     * @var int|null
     */
    protected $hardLockThreshold;
    /**
     * @var int|null
     */
    protected $impersonationMaxSecs;
    /**
     * @var bool|null
     */
    protected $isDefault;
    /**
     * @var list<string>|null
     */
    protected $lockedMembers;
    /**
     * @var int|null
     */
    protected $personalIdleSecs;
    /**
     * @var bool|null
     */
    protected $photosEnabled;
    /**
     * @var int|null
     */
    protected $pinMinLength;
    /**
     * @var int|null
     */
    protected $pinReauthDays;
    /**
     * @var bool|null
     */
    protected $requireAttestation;
    /**
     * @var bool|null
     */
    protected $requireEnrolledDevice;
    /**
     * @var int|null
     */
    protected $sharedIdleSecs;
    /**
     * @var int|null
     */
    protected $shiftMaxSecs;
    /**
     * @var int|null
     */
    protected $softLockSecs;
    /**
     * @var int|null
     */
    protected $softLockThreshold;
    /**
     * @var int|null
     */
    protected $unenrolledIdleSecs;
    /**
     * @var string|null
     */
    protected $unlockKeyAttestation;
    /**
     * @var bool|null
     */
    protected $unlockKeysEnabled;
    /**
     * @var \DateTime|null
     */
    protected $updatedAt;
    /**
     * @var int|null
     */
    protected $workerCodeDigits;
    /**
     * @var bool|null
     */
    protected $workerMaySetOwnPhoto;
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
     * @return bool|null
     */
    public function getBadgeOnlyLogin(): ?bool
    {
        return $this->badgeOnlyLogin;
    }
    /**
     * @param bool|null $badgeOnlyLogin
     *
     * @return self
     */
    public function setBadgeOnlyLogin(?bool $badgeOnlyLogin): self
    {
        $this->initialized['badgeOnlyLogin'] = true;
        $this->badgeOnlyLogin = $badgeOnlyLogin;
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
     * @return int|null
     */
    public function getHardLockThreshold(): ?int
    {
        return $this->hardLockThreshold;
    }
    /**
     * @param int|null $hardLockThreshold
     *
     * @return self
     */
    public function setHardLockThreshold(?int $hardLockThreshold): self
    {
        $this->initialized['hardLockThreshold'] = true;
        $this->hardLockThreshold = $hardLockThreshold;
        return $this;
    }
    /**
     * @return int|null
     */
    public function getImpersonationMaxSecs(): ?int
    {
        return $this->impersonationMaxSecs;
    }
    /**
     * @param int|null $impersonationMaxSecs
     *
     * @return self
     */
    public function setImpersonationMaxSecs(?int $impersonationMaxSecs): self
    {
        $this->initialized['impersonationMaxSecs'] = true;
        $this->impersonationMaxSecs = $impersonationMaxSecs;
        return $this;
    }
    /**
     * @return bool|null
     */
    public function getIsDefault(): ?bool
    {
        return $this->isDefault;
    }
    /**
     * @param bool|null $isDefault
     *
     * @return self
     */
    public function setIsDefault(?bool $isDefault): self
    {
        $this->initialized['isDefault'] = true;
        $this->isDefault = $isDefault;
        return $this;
    }
    /**
     * @return list<string>|null
     */
    public function getLockedMembers(): ?array
    {
        return $this->lockedMembers;
    }
    /**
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
    /**
     * @return int|null
     */
    public function getPersonalIdleSecs(): ?int
    {
        return $this->personalIdleSecs;
    }
    /**
     * @param int|null $personalIdleSecs
     *
     * @return self
     */
    public function setPersonalIdleSecs(?int $personalIdleSecs): self
    {
        $this->initialized['personalIdleSecs'] = true;
        $this->personalIdleSecs = $personalIdleSecs;
        return $this;
    }
    /**
     * @return bool|null
     */
    public function getPhotosEnabled(): ?bool
    {
        return $this->photosEnabled;
    }
    /**
     * @param bool|null $photosEnabled
     *
     * @return self
     */
    public function setPhotosEnabled(?bool $photosEnabled): self
    {
        $this->initialized['photosEnabled'] = true;
        $this->photosEnabled = $photosEnabled;
        return $this;
    }
    /**
     * @return int|null
     */
    public function getPinMinLength(): ?int
    {
        return $this->pinMinLength;
    }
    /**
     * @param int|null $pinMinLength
     *
     * @return self
     */
    public function setPinMinLength(?int $pinMinLength): self
    {
        $this->initialized['pinMinLength'] = true;
        $this->pinMinLength = $pinMinLength;
        return $this;
    }
    /**
     * @return int|null
     */
    public function getPinReauthDays(): ?int
    {
        return $this->pinReauthDays;
    }
    /**
     * @param int|null $pinReauthDays
     *
     * @return self
     */
    public function setPinReauthDays(?int $pinReauthDays): self
    {
        $this->initialized['pinReauthDays'] = true;
        $this->pinReauthDays = $pinReauthDays;
        return $this;
    }
    /**
     * @return bool|null
     */
    public function getRequireAttestation(): ?bool
    {
        return $this->requireAttestation;
    }
    /**
     * @param bool|null $requireAttestation
     *
     * @return self
     */
    public function setRequireAttestation(?bool $requireAttestation): self
    {
        $this->initialized['requireAttestation'] = true;
        $this->requireAttestation = $requireAttestation;
        return $this;
    }
    /**
     * @return bool|null
     */
    public function getRequireEnrolledDevice(): ?bool
    {
        return $this->requireEnrolledDevice;
    }
    /**
     * @param bool|null $requireEnrolledDevice
     *
     * @return self
     */
    public function setRequireEnrolledDevice(?bool $requireEnrolledDevice): self
    {
        $this->initialized['requireEnrolledDevice'] = true;
        $this->requireEnrolledDevice = $requireEnrolledDevice;
        return $this;
    }
    /**
     * @return int|null
     */
    public function getSharedIdleSecs(): ?int
    {
        return $this->sharedIdleSecs;
    }
    /**
     * @param int|null $sharedIdleSecs
     *
     * @return self
     */
    public function setSharedIdleSecs(?int $sharedIdleSecs): self
    {
        $this->initialized['sharedIdleSecs'] = true;
        $this->sharedIdleSecs = $sharedIdleSecs;
        return $this;
    }
    /**
     * @return int|null
     */
    public function getShiftMaxSecs(): ?int
    {
        return $this->shiftMaxSecs;
    }
    /**
     * @param int|null $shiftMaxSecs
     *
     * @return self
     */
    public function setShiftMaxSecs(?int $shiftMaxSecs): self
    {
        $this->initialized['shiftMaxSecs'] = true;
        $this->shiftMaxSecs = $shiftMaxSecs;
        return $this;
    }
    /**
     * @return int|null
     */
    public function getSoftLockSecs(): ?int
    {
        return $this->softLockSecs;
    }
    /**
     * @param int|null $softLockSecs
     *
     * @return self
     */
    public function setSoftLockSecs(?int $softLockSecs): self
    {
        $this->initialized['softLockSecs'] = true;
        $this->softLockSecs = $softLockSecs;
        return $this;
    }
    /**
     * @return int|null
     */
    public function getSoftLockThreshold(): ?int
    {
        return $this->softLockThreshold;
    }
    /**
     * @param int|null $softLockThreshold
     *
     * @return self
     */
    public function setSoftLockThreshold(?int $softLockThreshold): self
    {
        $this->initialized['softLockThreshold'] = true;
        $this->softLockThreshold = $softLockThreshold;
        return $this;
    }
    /**
     * @return int|null
     */
    public function getUnenrolledIdleSecs(): ?int
    {
        return $this->unenrolledIdleSecs;
    }
    /**
     * @param int|null $unenrolledIdleSecs
     *
     * @return self
     */
    public function setUnenrolledIdleSecs(?int $unenrolledIdleSecs): self
    {
        $this->initialized['unenrolledIdleSecs'] = true;
        $this->unenrolledIdleSecs = $unenrolledIdleSecs;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getUnlockKeyAttestation(): ?string
    {
        return $this->unlockKeyAttestation;
    }
    /**
     * @param string|null $unlockKeyAttestation
     *
     * @return self
     */
    public function setUnlockKeyAttestation(?string $unlockKeyAttestation): self
    {
        $this->initialized['unlockKeyAttestation'] = true;
        $this->unlockKeyAttestation = $unlockKeyAttestation;
        return $this;
    }
    /**
     * @return bool|null
     */
    public function getUnlockKeysEnabled(): ?bool
    {
        return $this->unlockKeysEnabled;
    }
    /**
     * @param bool|null $unlockKeysEnabled
     *
     * @return self
     */
    public function setUnlockKeysEnabled(?bool $unlockKeysEnabled): self
    {
        $this->initialized['unlockKeysEnabled'] = true;
        $this->unlockKeysEnabled = $unlockKeysEnabled;
        return $this;
    }
    /**
     * @return \DateTime|null
     */
    public function getUpdatedAt(): ?\DateTime
    {
        return $this->updatedAt;
    }
    /**
     * @param \DateTime|null $updatedAt
     *
     * @return self
     */
    public function setUpdatedAt(?\DateTime $updatedAt): self
    {
        $this->initialized['updatedAt'] = true;
        $this->updatedAt = $updatedAt;
        return $this;
    }
    /**
     * @return int|null
     */
    public function getWorkerCodeDigits(): ?int
    {
        return $this->workerCodeDigits;
    }
    /**
     * @param int|null $workerCodeDigits
     *
     * @return self
     */
    public function setWorkerCodeDigits(?int $workerCodeDigits): self
    {
        $this->initialized['workerCodeDigits'] = true;
        $this->workerCodeDigits = $workerCodeDigits;
        return $this;
    }
    /**
     * @return bool|null
     */
    public function getWorkerMaySetOwnPhoto(): ?bool
    {
        return $this->workerMaySetOwnPhoto;
    }
    /**
     * @param bool|null $workerMaySetOwnPhoto
     *
     * @return self
     */
    public function setWorkerMaySetOwnPhoto(?bool $workerMaySetOwnPhoto): self
    {
        $this->initialized['workerMaySetOwnPhoto'] = true;
        $this->workerMaySetOwnPhoto = $workerMaySetOwnPhoto;
        return $this;
    }
}