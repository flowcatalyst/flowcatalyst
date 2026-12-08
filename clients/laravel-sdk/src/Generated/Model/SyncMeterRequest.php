<?php

namespace FlowCatalyst\Generated\Model;

class SyncMeterRequest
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
     * {application}:{subdomain}:{aggregate}:{meter}; the first segment is the application of the path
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
     * 1 to 100 characters, shown on the operator's pages and statements
     *
     * @var string|null
     */
    protected $name;
    /**
     * [a-z][a-z0-9-]{0,31}, such as count, bytes or seconds; never changes once synced
     *
     * @var string|null
     */
    protected $unit;
    /**
     * {application}:{subdomain}:{aggregate}:{meter}; the first segment is the application of the path
     *
     * @return string|null
     */
    public function getCode(): ?string
    {
        return $this->code;
    }
    /**
     * {application}:{subdomain}:{aggregate}:{meter}; the first segment is the application of the path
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
     * 1 to 100 characters, shown on the operator's pages and statements
     *
     * @return string|null
     */
    public function getName(): ?string
    {
        return $this->name;
    }
    /**
     * 1 to 100 characters, shown on the operator's pages and statements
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
     * [a-z][a-z0-9-]{0,31}, such as count, bytes or seconds; never changes once synced
     *
     * @return string|null
     */
    public function getUnit(): ?string
    {
        return $this->unit;
    }
    /**
     * [a-z][a-z0-9-]{0,31}, such as count, bytes or seconds; never changes once synced
     *
     * @param string|null $unit
     *
     * @return self
     */
    public function setUnit(?string $unit): self
    {
        $this->initialized['unit'] = true;
        $this->unit = $unit;
        return $this;
    }
}