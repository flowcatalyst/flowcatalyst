<?php

namespace FlowCatalyst\Generated\Model;

class FieldPolicyMembers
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
     * @var FieldPolicyBoolMember|null
     */
    protected $badgeOnlyLogin;
    /**
     * @var FieldPolicyIntMember|null
     */
    protected $personalIdleSecs;
    /**
     * @var FieldPolicyBoolMember|null
     */
    protected $photosEnabled;
    /**
     * @var FieldPolicyBoolMember|null
     */
    protected $requireEnrolledDevice;
    /**
     * @var FieldPolicyIntMember|null
     */
    protected $sharedIdleSecs;
    /**
     * @var FieldPolicyIntMember|null
     */
    protected $shiftMaxSecs;
    /**
     * @var FieldPolicyIntMember|null
     */
    protected $unenrolledIdleSecs;
    /**
     * @var FieldPolicyBoolMember|null
     */
    protected $unlockKeysEnabled;
    /**
     * @return FieldPolicyBoolMember|null
     */
    public function getBadgeOnlyLogin(): ?FieldPolicyBoolMember
    {
        return $this->badgeOnlyLogin;
    }
    /**
     * @param FieldPolicyBoolMember|null $badgeOnlyLogin
     *
     * @return self
     */
    public function setBadgeOnlyLogin(?FieldPolicyBoolMember $badgeOnlyLogin): self
    {
        $this->initialized['badgeOnlyLogin'] = true;
        $this->badgeOnlyLogin = $badgeOnlyLogin;
        return $this;
    }
    /**
     * @return FieldPolicyIntMember|null
     */
    public function getPersonalIdleSecs(): ?FieldPolicyIntMember
    {
        return $this->personalIdleSecs;
    }
    /**
     * @param FieldPolicyIntMember|null $personalIdleSecs
     *
     * @return self
     */
    public function setPersonalIdleSecs(?FieldPolicyIntMember $personalIdleSecs): self
    {
        $this->initialized['personalIdleSecs'] = true;
        $this->personalIdleSecs = $personalIdleSecs;
        return $this;
    }
    /**
     * @return FieldPolicyBoolMember|null
     */
    public function getPhotosEnabled(): ?FieldPolicyBoolMember
    {
        return $this->photosEnabled;
    }
    /**
     * @param FieldPolicyBoolMember|null $photosEnabled
     *
     * @return self
     */
    public function setPhotosEnabled(?FieldPolicyBoolMember $photosEnabled): self
    {
        $this->initialized['photosEnabled'] = true;
        $this->photosEnabled = $photosEnabled;
        return $this;
    }
    /**
     * @return FieldPolicyBoolMember|null
     */
    public function getRequireEnrolledDevice(): ?FieldPolicyBoolMember
    {
        return $this->requireEnrolledDevice;
    }
    /**
     * @param FieldPolicyBoolMember|null $requireEnrolledDevice
     *
     * @return self
     */
    public function setRequireEnrolledDevice(?FieldPolicyBoolMember $requireEnrolledDevice): self
    {
        $this->initialized['requireEnrolledDevice'] = true;
        $this->requireEnrolledDevice = $requireEnrolledDevice;
        return $this;
    }
    /**
     * @return FieldPolicyIntMember|null
     */
    public function getSharedIdleSecs(): ?FieldPolicyIntMember
    {
        return $this->sharedIdleSecs;
    }
    /**
     * @param FieldPolicyIntMember|null $sharedIdleSecs
     *
     * @return self
     */
    public function setSharedIdleSecs(?FieldPolicyIntMember $sharedIdleSecs): self
    {
        $this->initialized['sharedIdleSecs'] = true;
        $this->sharedIdleSecs = $sharedIdleSecs;
        return $this;
    }
    /**
     * @return FieldPolicyIntMember|null
     */
    public function getShiftMaxSecs(): ?FieldPolicyIntMember
    {
        return $this->shiftMaxSecs;
    }
    /**
     * @param FieldPolicyIntMember|null $shiftMaxSecs
     *
     * @return self
     */
    public function setShiftMaxSecs(?FieldPolicyIntMember $shiftMaxSecs): self
    {
        $this->initialized['shiftMaxSecs'] = true;
        $this->shiftMaxSecs = $shiftMaxSecs;
        return $this;
    }
    /**
     * @return FieldPolicyIntMember|null
     */
    public function getUnenrolledIdleSecs(): ?FieldPolicyIntMember
    {
        return $this->unenrolledIdleSecs;
    }
    /**
     * @param FieldPolicyIntMember|null $unenrolledIdleSecs
     *
     * @return self
     */
    public function setUnenrolledIdleSecs(?FieldPolicyIntMember $unenrolledIdleSecs): self
    {
        $this->initialized['unenrolledIdleSecs'] = true;
        $this->unenrolledIdleSecs = $unenrolledIdleSecs;
        return $this;
    }
    /**
     * @return FieldPolicyBoolMember|null
     */
    public function getUnlockKeysEnabled(): ?FieldPolicyBoolMember
    {
        return $this->unlockKeysEnabled;
    }
    /**
     * @param FieldPolicyBoolMember|null $unlockKeysEnabled
     *
     * @return self
     */
    public function setUnlockKeysEnabled(?FieldPolicyBoolMember $unlockKeysEnabled): self
    {
        $this->initialized['unlockKeysEnabled'] = true;
        $this->unlockKeysEnabled = $unlockKeysEnabled;
        return $this;
    }
}