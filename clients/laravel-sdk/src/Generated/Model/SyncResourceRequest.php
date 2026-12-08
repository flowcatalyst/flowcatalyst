<?php

namespace FlowCatalyst\Generated\Model;

class SyncResourceRequest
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
     * 1 to 100 characters, shown on the page where a person approves an agent
     *
     * @var string|null
     */
    protected $name;
    /**
     * The resource's URI, such as the application's MCP endpoint: https (http only on a loopback host), no query, no fragment. Stored and compared in canonical form (lower-case scheme and host, no default port)
     *
     * @var string|null
     */
    protected $uri;
    /**
     * 1 to 100 characters, shown on the page where a person approves an agent
     *
     * @return string|null
     */
    public function getName(): ?string
    {
        return $this->name;
    }
    /**
     * 1 to 100 characters, shown on the page where a person approves an agent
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
     * The resource's URI, such as the application's MCP endpoint: https (http only on a loopback host), no query, no fragment. Stored and compared in canonical form (lower-case scheme and host, no default port)
     *
     * @return string|null
     */
    public function getUri(): ?string
    {
        return $this->uri;
    }
    /**
     * The resource's URI, such as the application's MCP endpoint: https (http only on a loopback host), no query, no fragment. Stored and compared in canonical form (lower-case scheme and host, no default port)
     *
     * @param string|null $uri
     *
     * @return self
     */
    public function setUri(?string $uri): self
    {
        $this->initialized['uri'] = true;
        $this->uri = $uri;
        return $this;
    }
}