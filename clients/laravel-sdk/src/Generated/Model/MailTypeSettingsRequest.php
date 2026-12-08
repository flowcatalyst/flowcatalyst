<?php

namespace FlowCatalyst\Generated\Model;

use FlowCatalyst\Generated\Runtime\AdditionalAndPatternProperties;
use FlowCatalyst\Generated\Runtime\AdditionalPropertiesInterface;
class MailTypeSettingsRequest implements AdditionalPropertiesInterface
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
     * Skips the per-recipient cap and the limits (and nothing else)
     *
     * @var bool|null
     */
    protected $essential;
    /**
     * 0 to 86400; null returns to the declared window; 0 turns repeat protection off
     *
     * @var int|null
     */
    protected $repeatWindowSeconds;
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
     * Skips the per-recipient cap and the limits (and nothing else)
     *
     * @return bool|null
     */
    public function getEssential(): ?bool
    {
        return $this->essential;
    }
    /**
     * Skips the per-recipient cap and the limits (and nothing else)
     *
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
     * 0 to 86400; null returns to the declared window; 0 turns repeat protection off
     *
     * @return int|null
     */
    public function getRepeatWindowSeconds(): ?int
    {
        return $this->repeatWindowSeconds;
    }
    /**
     * 0 to 86400; null returns to the declared window; 0 turns repeat protection off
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
    public function definedProperties(): array
    {
        return ['dollarSchema' => ['$schema', 'getDollarSchema', 'setDollarSchema'], 'essential' => ['essential', 'getEssential', 'setEssential'], 'repeatWindowSeconds' => ['repeatWindowSeconds', 'getRepeatWindowSeconds', 'setRepeatWindowSeconds']];
    }
}