<?php

namespace FlowCatalyst\Generated\Model;

use FlowCatalyst\Generated\Runtime\AdditionalAndPatternProperties;
use FlowCatalyst\Generated\Runtime\AdditionalPropertiesInterface;
class MailSettings implements AdditionalPropertiesInterface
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
     * A URL to the JSON Schema for this object.
     *
     * @var string|null
     */
    protected $dollarSchema;
    /**
     * Default 500
     *
     * @var int|null
     */
    protected $ingestBurst;
    /**
     * Answer 429 to the application's MAIL batches (its outbox keeps the rows)
     *
     * @var bool|null
     */
    protected $ingestPaused;
    /**
     * Messages a second, per process (default 50)
     *
     * @var int|null
     */
    protected $ingestRate;
    /**
     * Deliveries to one address a day (default 100)
     *
     * @var int|null
     */
    protected $recipientPerDay;
    /**
     * Deliveries to one address an hour (default 20)
     *
     * @var int|null
     */
    protected $recipientPerHour;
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
     * Default 500
     *
     * @return int|null
     */
    public function getIngestBurst(): ?int
    {
        return $this->ingestBurst;
    }
    /**
     * Default 500
     *
     * @param int|null $ingestBurst
     *
     * @return self
     */
    public function setIngestBurst(?int $ingestBurst): self
    {
        $this->initialized['ingestBurst'] = true;
        $this->ingestBurst = $ingestBurst;
        return $this;
    }
    /**
     * Answer 429 to the application's MAIL batches (its outbox keeps the rows)
     *
     * @return bool|null
     */
    public function getIngestPaused(): ?bool
    {
        return $this->ingestPaused;
    }
    /**
     * Answer 429 to the application's MAIL batches (its outbox keeps the rows)
     *
     * @param bool|null $ingestPaused
     *
     * @return self
     */
    public function setIngestPaused(?bool $ingestPaused): self
    {
        $this->initialized['ingestPaused'] = true;
        $this->ingestPaused = $ingestPaused;
        return $this;
    }
    /**
     * Messages a second, per process (default 50)
     *
     * @return int|null
     */
    public function getIngestRate(): ?int
    {
        return $this->ingestRate;
    }
    /**
     * Messages a second, per process (default 50)
     *
     * @param int|null $ingestRate
     *
     * @return self
     */
    public function setIngestRate(?int $ingestRate): self
    {
        $this->initialized['ingestRate'] = true;
        $this->ingestRate = $ingestRate;
        return $this;
    }
    /**
     * Deliveries to one address a day (default 100)
     *
     * @return int|null
     */
    public function getRecipientPerDay(): ?int
    {
        return $this->recipientPerDay;
    }
    /**
     * Deliveries to one address a day (default 100)
     *
     * @param int|null $recipientPerDay
     *
     * @return self
     */
    public function setRecipientPerDay(?int $recipientPerDay): self
    {
        $this->initialized['recipientPerDay'] = true;
        $this->recipientPerDay = $recipientPerDay;
        return $this;
    }
    /**
     * Deliveries to one address an hour (default 20)
     *
     * @return int|null
     */
    public function getRecipientPerHour(): ?int
    {
        return $this->recipientPerHour;
    }
    /**
     * Deliveries to one address an hour (default 20)
     *
     * @param int|null $recipientPerHour
     *
     * @return self
     */
    public function setRecipientPerHour(?int $recipientPerHour): self
    {
        $this->initialized['recipientPerHour'] = true;
        $this->recipientPerHour = $recipientPerHour;
        return $this;
    }
    public function definedProperties(): array
    {
        return ['dollarSchema' => ['$schema', 'getDollarSchema', 'setDollarSchema'], 'ingestBurst' => ['ingestBurst', 'getIngestBurst', 'setIngestBurst'], 'ingestPaused' => ['ingestPaused', 'getIngestPaused', 'setIngestPaused'], 'ingestRate' => ['ingestRate', 'getIngestRate', 'setIngestRate'], 'recipientPerDay' => ['recipientPerDay', 'getRecipientPerDay', 'setRecipientPerDay'], 'recipientPerHour' => ['recipientPerHour', 'getRecipientPerHour', 'setRecipientPerHour']];
    }
}