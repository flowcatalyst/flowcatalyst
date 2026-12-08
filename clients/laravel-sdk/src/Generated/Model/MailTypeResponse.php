<?php

namespace FlowCatalyst\Generated\Model;

class MailTypeResponse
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
     * @var string|null
     */
    protected $applicationCode;
    /**
     * @var string|null
     */
    protected $code;
    /**
     * @var int|null
     */
    protected $declaredRepeatWindowSeconds;
    /**
     * @var string|null
     */
    protected $description;
    /**
     * @var bool|null
     */
    protected $essential;
    /**
     * @var string|null
     */
    protected $id;
    /**
     * @var string|null
     */
    protected $meterId;
    /**
     * @var string|null
     */
    protected $name;
    /**
     * The operator's window; null: the declared one is in force
     *
     * @var int|null
     */
    protected $repeatWindowSeconds;
    /**
     * @return string|null
     */
    public function getApplicationCode(): ?string
    {
        return $this->applicationCode;
    }
    /**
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
    public function getCode(): ?string
    {
        return $this->code;
    }
    /**
     * @param string|null $code
     *
     * @return self
     */
    public function setCode(?string $code): self
    {
        $this->initialized['code'] = true;
        $this->code = $code;
        return $this;
    }
    /**
     * @return int|null
     */
    public function getDeclaredRepeatWindowSeconds(): ?int
    {
        return $this->declaredRepeatWindowSeconds;
    }
    /**
     * @param int|null $declaredRepeatWindowSeconds
     *
     * @return self
     */
    public function setDeclaredRepeatWindowSeconds(?int $declaredRepeatWindowSeconds): self
    {
        $this->initialized['declaredRepeatWindowSeconds'] = true;
        $this->declaredRepeatWindowSeconds = $declaredRepeatWindowSeconds;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getDescription(): ?string
    {
        return $this->description;
    }
    /**
     * @param string|null $description
     *
     * @return self
     */
    public function setDescription(?string $description): self
    {
        $this->initialized['description'] = true;
        $this->description = $description;
        return $this;
    }
    /**
     * @return bool|null
     */
    public function getEssential(): ?bool
    {
        return $this->essential;
    }
    /**
     * @param bool|null $essential
     *
     * @return self
     */
    public function setEssential(?bool $essential): self
    {
        $this->initialized['essential'] = true;
        $this->essential = $essential;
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
     * @return string|null
     */
    public function getMeterId(): ?string
    {
        return $this->meterId;
    }
    /**
     * @param string|null $meterId
     *
     * @return self
     */
    public function setMeterId(?string $meterId): self
    {
        $this->initialized['meterId'] = true;
        $this->meterId = $meterId;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getName(): ?string
    {
        return $this->name;
    }
    /**
     * @param string|null $name
     *
     * @return self
     */
    public function setName(?string $name): self
    {
        $this->initialized['name'] = true;
        $this->name = $name;
        return $this;
    }
    /**
     * The operator's window; null: the declared one is in force
     *
     * @return int|null
     */
    public function getRepeatWindowSeconds(): ?int
    {
        return $this->repeatWindowSeconds;
    }
    /**
     * The operator's window; null: the declared one is in force
     *
     * @param int|null $repeatWindowSeconds
     *
     * @return self
     */
    public function setRepeatWindowSeconds(?int $repeatWindowSeconds): self
    {
        $this->initialized['repeatWindowSeconds'] = true;
        $this->repeatWindowSeconds = $repeatWindowSeconds;
        return $this;
    }
}