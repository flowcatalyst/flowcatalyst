<?php

namespace FlowCatalyst\Generated\Model;

class MailSendersResponse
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
     * @var list<MailSenderResponse>|null
     */
    protected $senders;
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
     * @return list<MailSenderResponse>|null
     */
    public function getSenders(): ?array
    {
        return $this->senders;
    }
    /**
     * @param list<MailSenderResponse>|null $senders
     *
     * @return self
     */
    public function setSenders(?array $senders): self
    {
        $this->initialized['senders'] = true;
        $this->senders = $senders;
        return $this;
    }
}