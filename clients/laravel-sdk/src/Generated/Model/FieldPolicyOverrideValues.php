<?php

namespace FlowCatalyst\Generated\Model;

class FieldPolicyOverrideValues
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
    protected $badgeOnlyLogin;
    /**
     * 60 to 86400
     *
     * @var int|null
     */
    protected $personalIdleSecs;
    /**
     * @var bool|null
     */
    protected $photosEnabled;
    /**
     * @var bool|null
     */
    protected $requireEnrolledDevice;
    /**
     * 60 to 86400
     *
     * @var int|null
     */
    protected $sharedIdleSecs;
    /**
     * 3600 to 86400
     *
     * @var int|null
     */
    protected $shiftMaxSecs;
    /**
     * 60 to 86400
     *
     * @var int|null
     */
    protected $unenrolledIdleSecs;
    /**
     * @var bool|null
     */
    protected $unlockKeysEnabled;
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
     * 60 to 86400
     *
     * @return int|null
     */
    public function getPersonalIdleSecs(): ?int
    {
        return $this->personalIdleSecs;
    }
    /**
     * 60 to 86400
     *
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
     * 60 to 86400
     *
     * @return int|null
     */
    public function getSharedIdleSecs(): ?int
    {
        return $this->sharedIdleSecs;
    }
    /**
     * 60 to 86400
     *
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
     * 3600 to 86400
     *
     * @return int|null
     */
    public function getShiftMaxSecs(): ?int
    {
        return $this->shiftMaxSecs;
    }
    /**
     * 3600 to 86400
     *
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
     * 60 to 86400
     *
     * @return int|null
     */
    public function getUnenrolledIdleSecs(): ?int
    {
        return $this->unenrolledIdleSecs;
    }
    /**
     * 60 to 86400
     *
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
}