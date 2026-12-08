<?php

namespace FlowCatalyst\Generated\Model;

class ClientStateOffboarding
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
     * When the operator announced it
     *
     * @var \DateTime|null
     */
    protected $announcedAt;
    /**
     * When the application claimed it; absent before a claim
     *
     * @var \DateTime|null
     */
    protected $claimedAt;
    /**
     * The offboarding's id (cof_...)
     *
     * @var string|null
     */
    protected $id;
    /**
     * By when the application must have destroyed the client's data and key
     *
     * @var \DateTime|null
     */
    protected $offboardDate;
    /**
     * When the operator announced it
     *
     * @return \DateTime|null
     */
    public function getAnnouncedAt(): ?\DateTime
    {
        return $this->announcedAt;
    }
    /**
     * When the operator announced it
     *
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
     * When the application claimed it; absent before a claim
     *
     * @return \DateTime|null
     */
    public function getClaimedAt(): ?\DateTime
    {
        return $this->claimedAt;
    }
    /**
     * When the application claimed it; absent before a claim
     *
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
}