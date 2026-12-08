<?php

namespace FlowCatalyst\Generated\Model;

use FlowCatalyst\Generated\Runtime\AdditionalAndPatternProperties;
use FlowCatalyst\Generated\Runtime\AdditionalPropertiesInterface;
class MailItem implements AdditionalPropertiesInterface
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
     * @var list<MailAddress>|null
     */
    protected $bcc;
    /**
     * @var list<MailAddress>|null
     */
    protected $cc;
    /**
     * The client's identifier (or its clt_ id); absent: a mail with no client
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
     * RFC 3339: a delivery not sent by then is dropped EXPIRED
     *
     * @var string|null
     */
    protected $expiresAt;
    /**
     * @var string|null
     */
    protected $html;
    /**
     * The message's id, 1 to 64 characters [0-9A-Za-z_-]: an item whose id the application already sent is answered DUPLICATE
     *
     * @var string|null
     */
    protected $id;
    /**
     * Optional, at most 100 bytes: a second item with the key is DUPLICATE
     *
     * @var string|null
     */
    protected $idempotencyKey;
    /**
     * Optional, at most 255 characters, no line break
     *
     * @var string|null
     */
    protected $reference;
    /**
     * @var string|null
     */
    protected $replyTo;
    /**
     * A sender code of the application ([a-z][a-z0-9-]*); default when absent
     *
     * @var string|null
     */
    protected $sender;
    /**
     * 1 to 255 characters, no line break
     *
     * @var string|null
     */
    protected $subject;
    /**
     * @var string|null
     */
    protected $text;
    /**
     * At least one; to, cc and bcc together at most 50
     *
     * @var list<MailAddress>|null
     */
    protected $to;
    /**
     * A synced mail type of an application the caller reaches
     *
     * @var string|null
     */
    protected $type;
    /**
     * @return list<MailAddress>|null
     */
    public function getBcc(): ?array
    {
        return $this->bcc;
    }
    /**
     * @param list<MailAddress>|null $bcc
     *
     * @return self
     */
    public function setBcc(?array $bcc): self
    {
        $this->initialized['bcc'] = true;
        $this->bcc = $bcc;
        return $this;
    }
    /**
     * @return list<MailAddress>|null
     */
    public function getCc(): ?array
    {
        return $this->cc;
    }
    /**
     * @param list<MailAddress>|null $cc
     *
     * @return self
     */
    public function setCc(?array $cc): self
    {
        $this->initialized['cc'] = true;
        $this->cc = $cc;
        return $this;
    }
    /**
     * The client's identifier (or its clt_ id); absent: a mail with no client
     *
     * @return string|null
     */
    public function getClientCode(): ?string
    {
        return $this->clientCode;
    }
    /**
     * The client's identifier (or its clt_ id); absent: a mail with no client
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
     * RFC 3339: a delivery not sent by then is dropped EXPIRED
     *
     * @return string|null
     */
    public function getExpiresAt(): ?string
    {
        return $this->expiresAt;
    }
    /**
     * RFC 3339: a delivery not sent by then is dropped EXPIRED
     *
     * @param string|null $expiresAt
     *
     * @return self
     */
    public function setExpiresAt(?string $expiresAt): self
    {
        $this->initialized['expiresAt'] = true;
        $this->expiresAt = $expiresAt;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getHtml(): ?string
    {
        return $this->html;
    }
    /**
     * @param string|null $html
     *
     * @return self
     */
    public function setHtml(?string $html): self
    {
        $this->initialized['html'] = true;
        $this->html = $html;
        return $this;
    }
    /**
     * The message's id, 1 to 64 characters [0-9A-Za-z_-]: an item whose id the application already sent is answered DUPLICATE
     *
     * @return string|null
     */
    public function getId(): ?string
    {
        return $this->id;
    }
    /**
     * The message's id, 1 to 64 characters [0-9A-Za-z_-]: an item whose id the application already sent is answered DUPLICATE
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
     * Optional, at most 100 bytes: a second item with the key is DUPLICATE
     *
     * @return string|null
     */
    public function getIdempotencyKey(): ?string
    {
        return $this->idempotencyKey;
    }
    /**
     * Optional, at most 100 bytes: a second item with the key is DUPLICATE
     *
     * @param string|null $idempotencyKey
     *
     * @return self
     */
    public function setIdempotencyKey(?string $idempotencyKey): self
    {
        $this->initialized['idempotencyKey'] = true;
        $this->idempotencyKey = $idempotencyKey;
        return $this;
    }
    /**
     * Optional, at most 255 characters, no line break
     *
     * @return string|null
     */
    public function getReference(): ?string
    {
        return $this->reference;
    }
    /**
     * Optional, at most 255 characters, no line break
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
    /**
     * @return string|null
     */
    public function getReplyTo(): ?string
    {
        return $this->replyTo;
    }
    /**
     * @param string|null $replyTo
     *
     * @return self
     */
    public function setReplyTo(?string $replyTo): self
    {
        $this->initialized['replyTo'] = true;
        $this->replyTo = $replyTo;
        return $this;
    }
    /**
     * A sender code of the application ([a-z][a-z0-9-]*); default when absent
     *
     * @return string|null
     */
    public function getSender(): ?string
    {
        return $this->sender;
    }
    /**
     * A sender code of the application ([a-z][a-z0-9-]*); default when absent
     *
     * @param string|null $sender
     *
     * @return self
     */
    public function setSender(?string $sender): self
    {
        $this->initialized['sender'] = true;
        $this->sender = $sender;
        return $this;
    }
    /**
     * 1 to 255 characters, no line break
     *
     * @return string|null
     */
    public function getSubject(): ?string
    {
        return $this->subject;
    }
    /**
     * 1 to 255 characters, no line break
     *
     * @param string|null $subject
     *
     * @return self
     */
    public function setSubject(?string $subject): self
    {
        $this->initialized['subject'] = true;
        $this->subject = $subject;
        return $this;
    }
    /**
     * @return string|null
     */
    public function getText(): ?string
    {
        return $this->text;
    }
    /**
     * @param string|null $text
     *
     * @return self
     */
    public function setText(?string $text): self
    {
        $this->initialized['text'] = true;
        $this->text = $text;
        return $this;
    }
    /**
     * At least one; to, cc and bcc together at most 50
     *
     * @return list<MailAddress>|null
     */
    public function getTo(): ?array
    {
        return $this->to;
    }
    /**
     * At least one; to, cc and bcc together at most 50
     *
     * @param list<MailAddress>|null $to
     *
     * @return self
     */
    public function setTo(?array $to): self
    {
        $this->initialized['to'] = true;
        $this->to = $to;
        return $this;
    }
    /**
     * A synced mail type of an application the caller reaches
     *
     * @return string|null
     */
    public function getType(): ?string
    {
        return $this->type;
    }
    /**
     * A synced mail type of an application the caller reaches
     *
     * @param string|null $type
     *
     * @return self
     */
    public function setType(?string $type): self
    {
        $this->initialized['type'] = true;
        $this->type = $type;
        return $this;
    }
    public function definedProperties(): array
    {
        return ['bcc' => ['bcc', 'getBcc', 'setBcc'], 'cc' => ['cc', 'getCc', 'setCc'], 'clientCode' => ['clientCode', 'getClientCode', 'setClientCode'], 'correlationId' => ['correlationId', 'getCorrelationId', 'setCorrelationId'], 'expiresAt' => ['expiresAt', 'getExpiresAt', 'setExpiresAt'], 'html' => ['html', 'getHtml', 'setHtml'], 'id' => ['id', 'getId', 'setId'], 'idempotencyKey' => ['idempotencyKey', 'getIdempotencyKey', 'setIdempotencyKey'], 'reference' => ['reference', 'getReference', 'setReference'], 'replyTo' => ['replyTo', 'getReplyTo', 'setReplyTo'], 'sender' => ['sender', 'getSender', 'setSender'], 'subject' => ['subject', 'getSubject', 'setSubject'], 'text' => ['text', 'getText', 'setText'], 'to' => ['to', 'getTo', 'setTo'], 'type' => ['type', 'getType', 'setType']];
    }
}