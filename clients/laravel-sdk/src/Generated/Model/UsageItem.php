<?php

namespace FlowCatalyst\Generated\Model;

use FlowCatalyst\Generated\Runtime\AdditionalAndPatternProperties;
use FlowCatalyst\Generated\Runtime\AdditionalPropertiesInterface;
class UsageItem implements AdditionalPropertiesInterface
{
    use AdditionalAndPatternProperties;
    /**
     * @var array
     */
    protected $initialized = [];
    public function isInitialized($property): bool
    {
        return array_key_exists($property, $this->initialized);
    }
    /**
     * The client's identifier (or its clt_ id); the caller must reach it and the meter's application serve it
     *
     * @var string|null
     */
    protected $clientCode;
    /**
     * 1 to 100 characters
     *
     * @var string|null
     */
    protected $correlationId;
    /**
     * The entry's id, 1 to 64 characters [0-9A-Za-z_-]: an item whose id and occurredAt the application already sent is answered DUPLICATE and counted once
     *
     * @var string|null
     */
    protected $id;
    /**
     * A synced meter of the caller's application, {application}:{subdomain}:{aggregate}:{meter}
     *
     * @var string|null
     */
    protected $meter;
    /**
     * RFC 3339; decides the UTC hour, day and month the usage is counted in
     *
     * @var string|null
     */
    protected $occurredAt;
    /**
     * A JSON integer from 1 to 1000000000000
     *
     * @var mixed|null
     */
    protected $quantity;
    /**
     * Optional, at most 200 characters: the id of the thing the usage is for, never personal data
     *
     * @var string|null
     */
    protected $reference;
    /**
     * The client's identifier (or its clt_ id); the caller must reach it and the meter's application serve it
     *
     * @return string|null
     */
    public function getClientCode(): ?string
    {
        return $this->clientCode;
    }
    /**
     * The client's identifier (or its clt_ id); the caller must reach it and the meter's application serve it
     *
     * @param string|null $clientCode
     *
     * @return self
     */
    public function setClientCode(?string $clientCode): self
    {
        $this->initialized['clientCode'] = true;
        $this->clientCode = $clientCode;
        return $this;
    }
    /**
     * 1 to 100 characters
     *
     * @return string|null
     */
    public function getCorrelationId(): ?string
    {
        return $this->correlationId;
    }
    /**
     * 1 to 100 characters
     *
     * @param string|null $correlationId
     *
     * @return self
     */
    public function setCorrelationId(?string $correlationId): self
    {
        $this->initialized['correlationId'] = true;
        $this->correlationId = $correlationId;
        return $this;
    }
    /**
     * The entry's id, 1 to 64 characters [0-9A-Za-z_-]: an item whose id and occurredAt the application already sent is answered DUPLICATE and counted once
     *
     * @return string|null
     */
    public function getId(): ?string
    {
        return $this->id;
    }
    /**
     * The entry's id, 1 to 64 characters [0-9A-Za-z_-]: an item whose id and occurredAt the application already sent is answered DUPLICATE and counted once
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
     * A synced meter of the caller's application, {application}:{subdomain}:{aggregate}:{meter}
     *
     * @return string|null
     */
    public function getMeter(): ?string
    {
        return $this->meter;
    }
    /**
     * A synced meter of the caller's application, {application}:{subdomain}:{aggregate}:{meter}
     *
     * @param string|null $meter
     *
     * @return self
     */
    public function setMeter(?string $meter): self
    {
        $this->initialized['meter'] = true;
        $this->meter = $meter;
        return $this;
    }
    /**
     * RFC 3339; decides the UTC hour, day and month the usage is counted in
     *
     * @return string|null
     */
    public function getOccurredAt(): ?string
    {
        return $this->occurredAt;
    }
    /**
     * RFC 3339; decides the UTC hour, day and month the usage is counted in
     *
     * @param string|null $occurredAt
     *
     * @return self
     */
    public function setOccurredAt(?string $occurredAt): self
    {
        $this->initialized['occurredAt'] = true;
        $this->occurredAt = $occurredAt;
        return $this;
    }
    /**
     * A JSON integer from 1 to 1000000000000
     *
     * @return mixed
     */
    public function getQuantity()
    {
        return $this->quantity;
    }
    /**
     * A JSON integer from 1 to 1000000000000
     *
     * @param mixed $quantity
     *
     * @return self
     */
    public function setQuantity($quantity): self
    {
        $this->initialized['quantity'] = true;
        $this->quantity = $quantity;
        return $this;
    }
    /**
     * Optional, at most 200 characters: the id of the thing the usage is for, never personal data
     *
     * @return string|null
     */
    public function getReference(): ?string
    {
        return $this->reference;
    }
    /**
     * Optional, at most 200 characters: the id of the thing the usage is for, never personal data
     *
     * @param string|null $reference
     *
     * @return self
     */
    public function setReference(?string $reference): self
    {
        $this->initialized['reference'] = true;
        $this->reference = $reference;
        return $this;
    }
    public function definedProperties(): array
    {
        return ['clientCode' => ['clientCode', 'getClientCode', 'setClientCode'], 'correlationId' => ['correlationId', 'getCorrelationId', 'setCorrelationId'], 'id' => ['id', 'getId', 'setId'], 'meter' => ['meter', 'getMeter', 'setMeter'], 'occurredAt' => ['occurredAt', 'getOccurredAt', 'setOccurredAt'], 'quantity' => ['quantity', 'getQuantity', 'setQuantity'], 'reference' => ['reference', 'getReference', 'setReference']];
    }
}