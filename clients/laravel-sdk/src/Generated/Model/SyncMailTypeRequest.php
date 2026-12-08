<?php

namespace FlowCatalyst\Generated\Model;

class SyncMailTypeRequest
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
     * {application}:{subdomain}:{aggregate}:{message}; the first segment is the application of the path
     *
     * @var string|null
     */
    protected $code;
    /**
     * At most 1000 characters
     *
     * @var string|null
     */
    protected $description;
    /**
     * 1 to 100 characters, shown on the operator's pages
     *
     * @var string|null
     */
    protected $name;
    /**
     * The declared repeat window, 0 (off) to 86400; an operator's value overrides it and is kept
     *
     * @var int|null
     */
    protected $repeatWindowSeconds;
    /**
     * {application}:{subdomain}:{aggregate}:{message}; the first segment is the application of the path
     *
     * @return string|null
     */
    public function getCode(): ?string
    {
        return $this->code;
    }
    /**
     * {application}:{subdomain}:{aggregate}:{message}; the first segment is the application of the path
     *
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
     * At most 1000 characters
     *
     * @return string|null
     */
    public function getDescription(): ?string
    {
        return $this->description;
    }
    /**
     * At most 1000 characters
     *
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
     * 1 to 100 characters, shown on the operator's pages
     *
     * @return string|null
     */
    public function getName(): ?string
    {
        return $this->name;
    }
    /**
     * 1 to 100 characters, shown on the operator's pages
     *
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
     * The declared repeat window, 0 (off) to 86400; an operator's value overrides it and is kept
     *
     * @return int|null
     */
    public function getRepeatWindowSeconds(): ?int
    {
        return $this->repeatWindowSeconds;
    }
    /**
     * The declared repeat window, 0 (off) to 86400; an operator's value overrides it and is kept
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